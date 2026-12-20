package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/zip"
)

// A workingTree is the source that reads modules as they are on disk.
type workingTree struct {
	gitTimeout time.Duration
	now        time.Time
}

func archiveWorkingTree(ctx context.Context, o options, index io.Writer) error {
	v, err := workingTreeVersioning(o)
	if err != nil {
		return err
	}
	candidates := make([]candidate, 0, len(o.dirs))
	for _, dir := range o.dirs {
		c, err := workingTreeCandidate(dir, v)
		if err != nil {
			err = fmt.Errorf("%s: %w", dir, err)
			return err
		}
		candidates = append(candidates, c)
	}
	src := workingTree{gitTimeout: o.gitTimeout, now: time.Now().UTC()}
	err = archiveAll(ctx, o, src, candidates, index)
	return err
}

func workingTreeVersioning(o options) (versioning, error) {
	if o.version != "" {
		v := versioning{version: o.version}
		return v, nil
	}
	manifest, err := filepath.Abs(o.manifest)
	if err != nil {
		return versioning{}, err
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		return versioning{}, err
	}
	root := filepath.Dir(manifest)
	v, err := manifestVersioning(data, o.initial, func(key string) string {
		dir := filepath.Join(root, filepath.FromSlash(key))
		return dir
	})
	return v, err
}

func workingTreeCandidate(dir string, v versioning) (candidate, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return candidate{}, err
	}
	err = checkIndexable(abs)
	if err != nil {
		return candidate{}, err
	}
	version, err := v.of(abs)
	if err != nil {
		return candidate{}, err
	}
	gomod, err := os.ReadFile(filepath.Join(abs, "go.mod"))
	if err != nil {
		return candidate{}, err
	}
	c, err := newCandidate(abs, version, gomod)
	return c, err
}

func (t workingTree) location(c candidate) string { return c.dir }

func (t workingTree) time() time.Time { return t.now }

// create leaves the sums of the modules the run archives out of the go.sum.
func (t workingTree) create(ctx context.Context, zipPath string, c candidate, archived map[module.Version]bool) error {
	err := writeFile(zipPath, func(w io.Writer) error {
		err := t.write(ctx, w, c)
		return err
	})
	if err != nil {
		return err
	}
	err = dropArchivedSums(zipPath, c.mod, archived)
	return err
}

// write includes current source edits, while omitting the ignored build
// output a Git-backed release would never publish. Go's zip package still
// owns module boundaries, vendoring, symlinks and archive validity.
func (t workingTree) write(ctx context.Context, w io.Writer, c candidate) error {
	repo := repository{dir: c.dir, timeout: t.gitTimeout}
	inside, err := repo.gitLine(ctx, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		notRepository := ok && exit.ExitCode() == 128 &&
			strings.HasPrefix(string(exit.Stderr), "fatal: not a git repository")
		if notRepository {
			err = zip.CreateFromDir(w, c.mod, c.dir)
			return err
		}
		err = fmt.Errorf("identify archive working tree: %w", err)
		return err
	}
	if inside != "true" {
		err = errors.New("archive source is not a Git working tree")
		return err
	}
	listed, err := repo.git(ctx, "ls-files", "--cached", "--others", "--exclude-standard", "-z", "--", ".")
	if err != nil {
		err = fmt.Errorf("list archive source: %w", err)
		return err
	}
	paths := strings.Split(strings.TrimSuffix(string(listed), "\x00"), "\x00")
	slices.Sort(paths)
	paths = slices.Compact(paths)
	files := make([]zip.File, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		linked, err := hasSymlinkParent(c.dir, path)
		if err != nil {
			err = fmt.Errorf("inspect archive source %s: %w", path, err)
			return err
		}
		if linked {
			continue
		}
		file := workingTreeFile{root: c.dir, name: path}
		_, err = file.Lstat()
		if os.IsNotExist(err) {
			continue // A deleted tracked file is absent from the candidate too.
		}
		if err != nil {
			err = fmt.Errorf("stat archive source %s: %w", path, err)
			return err
		}
		files = append(files, file)
	}
	err = zip.Create(w, c.mod, files)
	return err
}

// Git can still list a tracked descendant after its directory is replaced by
// a symlink. Omit that subtree just as CreateFromDir does; never read through
// an ancestor link into a different source tree.
func hasSymlinkParent(root, name string) (bool, error) {
	for parent := filepath.Dir(filepath.FromSlash(name)); parent != "."; parent = filepath.Dir(parent) {
		info, err := os.Lstat(filepath.Join(root, parent))
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 {
			return true, nil
		}
	}
	return false, nil
}

type workingTreeFile struct{ root, name string }

func (f workingTreeFile) Path() string { return f.name }
func (f workingTreeFile) Lstat() (os.FileInfo, error) {
	info, err := os.Lstat(filepath.Join(f.root, filepath.FromSlash(f.name)))
	return info, err
}
func (f workingTreeFile) Open() (io.ReadCloser, error) {
	file, err := os.Open(filepath.Join(f.root, filepath.FromSlash(f.name)))
	return file, err
}
