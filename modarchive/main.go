// Command modarchive writes module directories as a file-based Go module
// proxy using golang.org/x/mod/zip, with the same file-selection rules as the
// go command. It archives the working tree, or one exact Git revision with
// -revision. Every module takes -version, or its own release-please manifest
// version with -manifest, where a 0.0.0 bootstrap entry uses -initial-version
// instead.
//
// The output is one tab-separated module path, version and source directory
// per archive, suitable for a fresh-consumer build outside the workspace.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// options are the command line's flags and arguments.
type options struct {
	out        string
	manifest   string
	version    string
	initial    string
	repoRoot   string
	revision   string
	gitTimeout time.Duration
	private    bool
	dirs       []string
}

func main() {
	var o options
	flag.StringVar(&o.out, "out", "", "proxy directory to write; with -revision it must be empty")
	flag.StringVar(&o.manifest, "manifest", "", "release-please manifest to version each module by")
	flag.StringVar(&o.version, "version", "", "version to archive every module at, instead of -manifest")
	flag.StringVar(&o.initial, "initial-version", "v0.1.0", "candidate version for a 0.0.0 bootstrap entry")
	flag.StringVar(&o.repoRoot, "repo-root", "", "Git worktree root that -revision is read from")
	flag.StringVar(&o.revision, "revision", "", "Git revision to archive instead of the working tree")
	flag.DurationVar(&o.gitTimeout, "git-timeout", 30*time.Second, "deadline for each git command")
	flag.BoolVar(&o.private, "private", false, "the modules are not public: archive them without a LICENSE and with internal planning documents")
	flag.Parse()
	o.dirs = flag.Args()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, o, os.Stdout)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "modarchive:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o options, index io.Writer) error {
	err := o.validate()
	if err != nil {
		return err
	}
	err = forgetCallersRepository()
	if err != nil {
		return err
	}
	if o.revision != "" {
		err = archiveRevision(ctx, o, index)
		return err
	}
	err = archiveWorkingTree(ctx, o, index)
	return err
}

func (o options) validate() error {
	if o.out == "" || len(o.dirs) == 0 {
		err := errors.New("usage: modarchive -out DIR (-manifest FILE | -version VERSION) [-repo-root DIR -revision REV] MODULE_DIR [MODULE_DIR ...]")
		return err
	}
	if (o.manifest == "") == (o.version == "") {
		err := errors.New("pass exactly one of -manifest and -version")
		return err
	}
	if (o.repoRoot == "") != (o.revision == "") {
		err := errors.New("pass -repo-root and -revision together")
		return err
	}
	if !canonicalVersion(o.initial) {
		err := fmt.Errorf("initial version %q is not a canonical semantic version", o.initial)
		return err
	}
	if o.version != "" && !canonicalVersion(o.version) {
		err := fmt.Errorf("version %q is not a canonical semantic version", o.version)
		return err
	}
	if o.gitTimeout <= 0 {
		err := fmt.Errorf("git timeout %s is not positive", o.gitTimeout)
		return err
	}
	return nil
}

func canonicalVersion(version string) bool {
	canonical := semver.Canonical(version)
	valid := semver.IsValid(version) && canonical == version
	return valid
}

// A versioning is the version a run archives each module at: version for
// every one of them, or else each module's release-please manifest entry.
type versioning struct {
	version string
	entries map[string]string // by module directory, as the run's source names it
	initial string            // stands for a 0.0.0 entry
}

// manifestVersioning reads a release-please manifest, whose keys are
// directories relative to its own; at names one as the run's source does.
func manifestVersioning(data []byte, initial string, at func(key string) string) (versioning, error) {
	var manifest map[string]string
	err := json.Unmarshal(data, &manifest)
	if err != nil {
		err = fmt.Errorf("parsing the release-please manifest: %w", err)
		return versioning{}, err
	}
	entries := make(map[string]string, len(manifest))
	for key, version := range manifest {
		entries[at(key)] = version
	}
	v := versioning{entries: entries, initial: initial}
	return v, nil
}

func (v versioning) of(dir string) (string, error) {
	if v.version != "" {
		return v.version, nil
	}
	entry, ok := v.entries[dir]
	if !ok {
		err := errors.New("no release-please manifest entry")
		return "", err
	}
	version := "v" + entry
	if version == "v0.0.0" {
		return v.initial, nil
	}
	return version, nil
}

// A candidate is a module and the version this run archives it at. dir is its
// directory, absolute in the working tree and relative to the repository root
// at a revision.
type candidate struct {
	dir   string
	mod   module.Version
	gomod []byte
}

// newCandidate checks gomod as a published module's must be: it names a valid
// module path and resolves without replace.
func newCandidate(dir, version string, gomod []byte) (candidate, error) {
	f, err := modfile.Parse("go.mod", gomod, nil)
	if err != nil {
		return candidate{}, err
	}
	if f.Module == nil {
		err = errors.New("go.mod declares no module path")
		return candidate{}, err
	}
	if len(f.Replace) != 0 {
		err = errors.New("published module must not contain replace directives")
		return candidate{}, err
	}
	mod := module.Version{Path: f.Module.Mod.Path, Version: version}
	err = module.Check(mod.Path, mod.Version)
	if err != nil {
		return candidate{}, err
	}
	if !canonicalVersion(version) {
		err = fmt.Errorf("version %q is not canonical", version)
		return candidate{}, err
	}
	c := candidate{dir: dir, mod: mod, gomod: gomod}
	return c, nil
}

// A source is where a run reads its modules from.
type source interface {
	// create writes c's module archive to the file at zipPath. archived are
	// the modules the run archives, c among them.
	create(ctx context.Context, zipPath string, c candidate, archived map[module.Version]bool) error
	// location is the directory the index gives for c.
	location(c candidate) string
	// time is when c's version was made, for its .info file.
	time() time.Time
}

// archiveAll archives each candidate and writes its line of the index.
func archiveAll(ctx context.Context, o options, src source, candidates []candidate, index io.Writer) error {
	archived := make(map[module.Version]bool, len(candidates))
	for _, c := range candidates {
		archived[c.mod] = true
	}
	for _, c := range candidates {
		location := src.location(c)
		err := archive(ctx, o, src, c, archived)
		if err != nil {
			err = fmt.Errorf("%s: %w", location, err)
			return err
		}
		_, err = fmt.Fprintf(index, "%s\t%s\t%s\n", c.mod.Path, c.mod.Version, location)
		if err != nil {
			return err
		}
	}
	return nil
}

// archive writes <escaped module>/@v/{list,version.info,version.mod,version.zip}
// for c.
func archive(ctx context.Context, o options, src source, c candidate, archived map[module.Version]bool) error {
	vdir, err := versionsDir(o.out, c.mod)
	if err != nil {
		return err
	}
	err = os.MkdirAll(vdir, 0o755)
	if err != nil {
		return err
	}
	version := c.mod.Version
	zipPath := filepath.Join(vdir, version+".zip")
	err = src.create(ctx, zipPath, c, archived)
	if err == nil && !o.private {
		err = checkPublicArchive(zipPath, archivePrefix(c.mod))
	}
	if err != nil {
		// A failed archive is never left for a consumer to download.
		err = errors.Join(err, os.RemoveAll(zipPath))
		return err
	}
	err = os.WriteFile(filepath.Join(vdir, version+".mod"), c.gomod, 0o644)
	if err != nil {
		return err
	}
	info, err := json.Marshal(struct {
		Version string
		Time    time.Time
	}{version, src.time()})
	if err != nil {
		return err
	}
	err = os.WriteFile(filepath.Join(vdir, version+".info"), info, 0o644)
	if err != nil {
		return err
	}
	err = os.WriteFile(filepath.Join(vdir, "list"), []byte(version+"\n"), 0o644)
	return err
}

// writeFile creates the file at name with what write puts in it.
func writeFile(name string, write func(io.Writer) error) (err error) {
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	err = write(f)
	return err
}

// versionsDir is the directory under the proxy at out that holds m's files.
func versionsDir(out string, m module.Version) (string, error) {
	escaped, err := module.EscapePath(m.Path)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(out, filepath.FromSlash(escaped), "@v")
	return dir, nil
}

// archivePrefix is what every file name in m's archive starts with.
func archivePrefix(m module.Version) string {
	prefix := m.Path + "@" + m.Version + "/"
	return prefix
}

// checkIndexable refuses a directory the line-based index cannot hold.
func checkIndexable(dir string) error {
	if strings.ContainsAny(dir, "\t\r\n") {
		err := fmt.Errorf("module directory %q contains a line delimiter", dir)
		return err
	}
	return nil
}
