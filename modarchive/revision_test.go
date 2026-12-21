package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// repositoryModule is the fixture repository's root module. Its .git element
// makes the go command take the repository from the path alone.
const repositoryModule = "example.com/lib.git"

// newRepository commits a root module, and one in plugin that inherits the
// repository's LICENSE. Its export attributes change what git archive writes,
// and nothing the go command downloads.
func newRepository(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, ".gitattributes", "ignored.txt export-ignore\nsubst.txt export-subst\n")
	writeFixture(t, root, "ignored.txt", "git archive leaves this out\n")
	writeFixture(t, root, "subst.txt", "git archive expands $Format:%H$\n")
	writeFixture(t, root, "LICENSE", "license\n")
	writeFixture(t, root, "go.mod", "module "+repositoryModule+"\n\ngo 1.26.0\n")
	writeFixture(t, root, "lib.go", "package lib\n")
	writeFixture(t, root, "vendor/modules.txt", "# vendored\n")
	writeFixture(t, root, "plugin/go.mod", "module "+repositoryModule+"/plugin\n\ngo 1.26.0\n")
	writeFixture(t, root, "plugin/plugin.go", "package plugin\n")
	gitFixture(t, root, "init", "--quiet", "--initial-branch=main")
	commitAll(t, root, "first")
	return root
}

func commitAll(t *testing.T, root, message string) {
	t.Helper()
	gitFixture(t, root, "add", "--all")
	gitFixture(t, root, "commit", "--quiet", "--message", message)
}

func revisionOptions(out, root string, dirs ...string) options {
	o := options{out: out, version: "v0.1.0", initial: "v0.1.0", repoRoot: root, revision: "HEAD", gitTimeout: time.Minute, dirs: dirs}
	return o
}

// archiveAt archives dirs of the repository at root and returns the receipt.
func archiveAt(t *testing.T, out, root string, dirs ...string) receipt {
	t.Helper()
	err := run(t.Context(), revisionOptions(out, root, dirs...), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var r receipt
	err = json.Unmarshal(data, &r)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type download struct{ Version, Sum, GoModSum, Error string }

// goModDownload is what go mod download reports for module at v0.1.0, through
// proxy and into a module cache of its own.
func goModDownload(t *testing.T, module, proxy string, env ...string) download {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "mod", "download", "-json", module+"@v0.1.0")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "GOPROXY="+proxy, "GOMODCACHE="+t.TempDir(), "GOFLAGS=-modcacherw",
		"GOSUMDB=off", "GOPRIVATE=", "GONOPROXY=none", "GOTOOLCHAIN=local", "GOWORK=off")
	cmd.Env = append(cmd.Env, env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, runErr := cmd.Output()
	var d download
	err := json.Unmarshal(out, &d)
	if err != nil {
		t.Fatalf("go mod download %s: %v\n%s%s", module, errors.Join(runErr, err), out, stderr.Bytes())
	}
	if d.Error != "" {
		t.Fatalf("go mod download %s: %s", module, d.Error)
	}
	return d
}

// The go command downloads the tagged modules from the repository itself, as
// it would to serve a release, and the same modules from the archives.
func TestRevisionArchiveIsWhatATagAtItPublishes(t *testing.T) {
	root := newRepository(t)
	gitFixture(t, root, "tag", "v0.1.0")
	gitFixture(t, root, "tag", "plugin/v0.1.0")
	out := t.TempDir()
	r := archiveAt(t, out, root, ".", "plugin")
	if len(r.Modules) != 2 {
		t.Fatalf("receipt lists %d modules, want 2", len(r.Modules))
	}
	fromRepository := []string{
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=url." + root + ".insteadOf",
		"GIT_CONFIG_VALUE_0=https://" + strings.TrimSuffix(repositoryModule, ".git"),
		"GIT_ALLOW_PROTOCOL=https:file",
	}
	for _, m := range r.Modules {
		tagged := goModDownload(t, m.Path, "direct", fromRepository...)
		archived := goModDownload(t, m.Path, "file://"+out)
		if archived != tagged {
			t.Errorf("%s from the archive: %+v\nfrom the tag: %+v", m.Path, archived, tagged)
		}
		recorded := download{Version: m.Version, Sum: m.Sum, GoModSum: m.GoModSum}
		if recorded != tagged {
			t.Errorf("%s in the receipt: %+v\nfrom the tag: %+v", m.Path, recorded, tagged)
		}
	}
}

func TestReceiptDescribesTheArchives(t *testing.T) {
	root := newRepository(t)
	out := t.TempDir()
	r := archiveAt(t, out, root, "plugin")
	commit := gitFixtureLine(t, root, "rev-parse", "HEAD")
	tree := gitFixtureLine(t, root, "rev-parse", "HEAD^{tree}")
	if r.Schema != 1 || r.Revision != commit || r.Tree != tree || r.Go == "" || len(r.Modules) != 1 {
		t.Fatalf("receipt = %+v, want commit %s and tree %s", r, commit, tree)
	}
	m := r.Modules[0]
	if m.Path != repositoryModule+"/plugin" || m.Directory != "plugin" || m.Version != "v0.1.0" {
		t.Errorf("module = %+v", m)
	}
	vdir := filepath.Join(out, repositoryModule, "plugin/@v")
	for name, want := range map[string]string{"v0.1.0.zip": m.ZipSHA256, "v0.1.0.mod": m.ModSHA256} {
		got, err := fileDigest(filepath.Join(vdir, name))
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s has digest %s, the receipt %s", name, got, want)
		}
	}
	var names []string
	for _, f := range m.Files {
		names = append(names, f.Path)
		content := archivedFile(t, out, m.Path, m.Version, f.Path)
		sum, err := digest(strings.NewReader(content))
		if err != nil {
			t.Fatal(err)
		}
		if f.SHA256 != sum || f.Size != uint64(len(content)) {
			t.Errorf("receipt gives %s as %s (%d bytes), the archive holds %s (%d bytes)", f.Path, f.SHA256, f.Size, sum, len(content))
		}
	}
	want := []string{"LICENSE", "go.mod", "plugin.go"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("files = %q, want %q", names, want)
	}
	data, err := os.ReadFile(filepath.Join(vdir, "v0.1.0.info"))
	if err != nil {
		t.Fatal(err)
	}
	var info struct{ Time time.Time }
	err = json.Unmarshal(data, &info)
	if err != nil {
		t.Fatal(err)
	}
	committed := gitFixtureLine(t, root, "show", "--no-patch", "--format=%cI", "HEAD")
	wantTime, err := time.Parse(time.RFC3339, committed)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Time.Equal(wantTime) {
		t.Errorf("version time = %s, want the commit's, %s", info.Time, wantTime)
	}
}

// Every checkout of a commit holds the same revision, whatever its kind and
// whatever its files and configuration say now, and is left as it was.
func TestRevisionArchiveReadsOnlyTheCommit(t *testing.T) {
	root := newRepository(t)
	// The commit has a parent, which the shallow clone doesn't.
	writeFixture(t, root, "lib.go", "package lib\n\nconst Second = true\n")
	commitAll(t, root, "second")
	want := archiveAt(t, t.TempDir(), root, ".", "plugin")
	linked := filepath.Join(t.TempDir(), "linked")
	gitFixture(t, root, "worktree", "add", "--quiet", "--detach", linked)
	shallow := filepath.Join(t.TempDir(), "shallow")
	gitFixture(t, root, "clone", "--quiet", "--depth=1", "file://"+root, shallow)
	// No branch of this clone reaches the commit, as in a pull request's
	// checkout in CI.
	gitFixture(t, shallow, "checkout", "--quiet", "--detach")
	gitFixture(t, shallow, "branch", "--quiet", "--delete", "--force", "main")
	gitFixture(t, shallow, "remote", "remove", "origin")
	for name, dir := range map[string]string{"ordinary": root, "linked worktree": linked, "shallow clone": shallow} {
		t.Run(name, func(t *testing.T) {
			writeFixture(t, dir, "go.mod", "not a go.mod\n")
			writeFixture(t, dir, "untracked.go", "package lib\n")
			attributes := gitFixtureLine(t, dir, "rev-parse", "--path-format=absolute", "--git-path", "info/attributes")
			writeFixture(t, filepath.Dir(attributes), filepath.Base(attributes), "lib.go export-ignore\n")
			before := gitFixtureLine(t, dir, "status", "--porcelain=v2", "--branch", "--untracked-files=all")
			got := archiveAt(t, t.TempDir(), dir, ".", "plugin")
			if !reflect.DeepEqual(got, want) {
				t.Errorf("receipt = %+v\nwant %+v", got, want)
			}
			after := gitFixtureLine(t, dir, "status", "--porcelain=v2", "--branch", "--untracked-files=all")
			if after != before {
				t.Errorf("the checkout changed:\n%s\nwas:\n%s", after, before)
			}
		})
	}
}

func TestRevisionArchiveTakesVersionsFromTheCommitsManifest(t *testing.T) {
	root := newRepository(t)
	writeFixture(t, root, "release/manifest.json", `{"..":"1.4.0","../plugin":"0.0.0"}`)
	commitAll(t, root, "release")
	writeFixture(t, root, "release/manifest.json", `{"..":"9.9.9","../plugin":"9.9.9"}`)
	for name, at := range map[string]func(string) string{
		"relative": func(p string) string { return p },
		"absolute": func(p string) string {
			abs := filepath.Join(root, p)
			return abs
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := revisionOptions(t.TempDir(), root, at("."), at("plugin"))
			o.version = ""
			o.manifest = at("release/manifest.json")
			var index bytes.Buffer
			err := run(t.Context(), o, &index)
			if err != nil {
				t.Fatal(err)
			}
			want := repositoryModule + "\tv1.4.0\t" + root + "\n" +
				repositoryModule + "/plugin\tv0.1.0\t" + filepath.Join(root, "plugin") + "\n"
			got := index.String()
			if got != want {
				t.Errorf("index:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestRevisionArchiveNeverWritesOverAnother(t *testing.T) {
	root := newRepository(t)
	out := t.TempDir()
	archiveAt(t, out, root, ".")
	before, err := fileDigest(filepath.Join(out, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "lib.go", "package lib // changed\n")
	commitAll(t, root, "second")
	err = run(t.Context(), revisionOptions(out, root, "."), io.Discard)
	refused := err != nil && strings.Contains(err.Error(), "is not empty")
	if !refused {
		t.Fatalf("err = %v, want the output refused", err)
	}
	after, err := fileDigest(filepath.Join(out, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Error("the refused run changed the receipt")
	}
}

func TestRevisionArchiveRefusesWhatAReleaseShouldNotPublish(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string // an empty content deletes the file
		dirs  []string
		want  string
	}{
		{"an internal planning document", map[string]string{"docs/plans/next.md": "Plan.\n"}, []string{"."}, "internal planning artifact"},
		{"an internal RFC reference", map[string]string{"lib.go": "package lib // RFC-0001\n"}, []string{"."}, "internal RFC reference"},
		{"a replace directive", map[string]string{"go.mod": "module " + repositoryModule + "\n\ngo 1.26.0\n\nreplace example.com/x => ./x\n"}, []string{"."}, "replace"},
		{"no license", map[string]string{"LICENSE": ""}, []string{"plugin"}, "no LICENSE"},
		{"an empty license", map[string]string{"LICENSE": " \n"}, []string{"plugin"}, "LICENSE is empty"},
		{"a directory without a module", nil, []string{"docs"}, "docs/go.mod"},
		{"a directory outside the repository", nil, []string{"../other"}, "outside the repository"},
		{"one module twice", nil, []string{"plugin", "./plugin/"}, "is also in plugin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newRepository(t)
			for name, content := range tc.files {
				if content != "" {
					writeFixture(t, root, name, content)
					continue
				}
				err := os.Remove(filepath.Join(root, name))
				if err != nil {
					t.Fatal(err)
				}
			}
			if len(tc.files) > 0 {
				commitAll(t, root, "unpublishable")
			}
			out := t.TempDir()
			err := run(t.Context(), revisionOptions(out, root, tc.dirs...), io.Discard)
			refused := err != nil && strings.Contains(err.Error(), tc.want)
			if !refused {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
			assertNoArchives(t, out)
		})
	}
}

func assertNoArchives(t *testing.T, out string) {
	t.Helper()
	err := filepath.WalkDir(out, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			t.Errorf("the refused run left %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPrivateModulesNeedNoLicenseAndKeepInternalDocs(t *testing.T) {
	root := newRepository(t)
	writeFixture(t, root, ".claude/rules.md", "Follows RFC-0001.\n")
	err := os.Remove(filepath.Join(root, "LICENSE"))
	if err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "private module")
	for name, o := range map[string]options{
		"revision":     revisionOptions(t.TempDir(), root, "."),
		"working tree": {out: t.TempDir(), version: "v0.1.0", initial: "v0.1.0", gitTimeout: time.Minute, dirs: []string{root}},
	} {
		t.Run(name, func(t *testing.T) {
			o.private = true
			err := run(t.Context(), o, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			got := archivedFile(t, o.out, repositoryModule, "v0.1.0", ".claude/rules.md")
			if got != "Follows RFC-0001.\n" {
				t.Errorf("archived document = %q", got)
			}
		})
	}
}

// A revision that releases modules together records their sums ahead of the
// tags. A sum the archives do not have would fail the release's consumers.
func TestRevisionArchiveChecksTheSumsItsModulesRecordOfEachOther(t *testing.T) {
	root := newRepository(t)
	released := archiveAt(t, t.TempDir(), root, ".").Modules[0]
	line := func(suffix, sum string) string {
		recorded := released.Path + " " + released.Version + suffix + " " + sum + "\n"
		return recorded
	}
	unrelated := "example.com/other v0.1.0 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"
	older := released.Path + " v0.0.9 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"
	matching := unrelated + older + line("", released.Sum) + line("/go.mod", released.GoModSum)
	writeFixture(t, root, "plugin/go.sum", matching)
	commitAll(t, root, "record the sums")
	out := t.TempDir()
	archiveAt(t, out, root, ".", "plugin")
	got := archivedFile(t, out, repositoryModule+"/plugin", "v0.1.0", "go.sum")
	if got != matching {
		t.Errorf("archived go.sum:\n%s\nwant it as committed:\n%s", got, matching)
	}
	writeFixture(t, root, "lib.go", "package lib // changed\n")
	commitAll(t, root, "change the module, not its sum")
	out = t.TempDir()
	err := run(t.Context(), revisionOptions(out, root, ".", "plugin"), io.Discard)
	refused := err != nil && strings.Contains(err.Error(), "go.sum records "+repositoryModule+" v0.1.0 as "+released.Sum)
	if !refused {
		t.Fatalf("err = %v, want the stale sum refused", err)
	}
	_, err = os.Stat(filepath.Join(out, "manifest.json"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused run left a receipt: %v", err)
	}
}

func TestRevisionArchiveRefusesADirectoryBelowTheRoot(t *testing.T) {
	root := newRepository(t)
	err := run(t.Context(), revisionOptions(t.TempDir(), filepath.Join(root, "plugin"), "."), io.Discard)
	refused := err != nil && strings.Contains(err.Error(), "is not the Git worktree root")
	if !refused {
		t.Fatalf("err = %v, want the repository root refused", err)
	}
}

func TestGitCommandsStopAtTheirDeadline(t *testing.T) {
	root := newRepository(t)
	o := revisionOptions(t.TempDir(), root, ".")
	o.gitTimeout = time.Nanosecond
	err := run(t.Context(), o, io.Discard)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("revision: err = %v, want the deadline", err)
	}
	src := revisionTree{objects: repository{dir: root, timeout: time.Nanosecond}, commit: "HEAD"}
	err = src.create(t.Context(), filepath.Join(t.TempDir(), "module.zip"), candidate{dir: "."}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("git archive: err = %v, want the deadline", err)
	}
}

// A git hook runs with variables naming its own repository.
func TestArchivesComeFromTheirDirectoriesInsideAGitHook(t *testing.T) {
	root := newRepository(t)
	want := archiveAt(t, t.TempDir(), root, ".")
	writeFixture(t, root, ".gitignore", "ignored.go\n")
	writeFixture(t, root, "ignored.go", "package lib\n")
	hook := t.TempDir()
	gitFixture(t, hook, "init", "--quiet")
	config, err := fileDigest(filepath.Join(hook, ".git/config"))
	if err != nil {
		t.Fatal(err)
	}
	callersRepository := func(t *testing.T) {
		t.Helper()
		t.Setenv("GIT_DIR", filepath.Join(hook, ".git"))
		t.Setenv("GIT_WORK_TREE", hook)
		t.Setenv("GIT_INDEX_FILE", filepath.Join(hook, ".git/index"))
	}
	t.Run("revision", func(t *testing.T) {
		callersRepository(t)
		got := archiveAt(t, t.TempDir(), root, ".")
		if !reflect.DeepEqual(got, want) {
			t.Errorf("receipt = %+v\nwant %+v", got, want)
		}
	})
	t.Run("working tree", func(t *testing.T) {
		callersRepository(t)
		out := t.TempDir()
		err := archiveAlone(t.Context(), out, "v0.1.0", root)
		if err != nil {
			t.Fatal(err)
		}
		files, err := receiptFiles(filepath.Join(out, repositoryModule, "@v/v0.1.0.zip"), repositoryModule+"@v0.1.0/")
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if f.Path == "ignored.go" {
				t.Error("the archive holds a file its repository ignores")
			}
		}
	})
	after, err := fileDigest(filepath.Join(hook, ".git/config"))
	if err != nil {
		t.Fatal(err)
	}
	if after != config {
		t.Error("the hook's repository was changed")
	}
}
