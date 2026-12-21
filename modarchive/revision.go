package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/zip"
)

// A revisionTree is the source that reads modules from one commit.
type revisionTree struct {
	root      string     // the caller's worktree root, for locations only
	objects   repository // holds the caller's objects and nothing else of its repository
	commit    string
	tree      string
	committed time.Time
}

// archiveRevision archives what a tag at the revision would publish, and
// writes the receipt last, so an output directory without one is unfinished.
func archiveRevision(ctx context.Context, o options, index io.Writer) (err error) {
	err = requireEmpty(o.out)
	if err != nil {
		return err
	}
	scratch, err := os.MkdirTemp("", "modarchive-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(scratch)) }()
	src, err := openRevision(ctx, o, scratch)
	if err != nil {
		return err
	}
	candidates, err := src.candidates(ctx, o)
	if err != nil {
		return err
	}
	err = archiveAll(ctx, o, src, candidates, index)
	if err != nil {
		return err
	}
	err = writeReceipt(o.out, src, candidates)
	return err
}

// requireEmpty makes dir, refusing one that holds anything: an archived
// revision is kept as evidence, so a run never writes over another's.
func requireEmpty(dir string) error {
	err := os.MkdirAll(dir, 0o755)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		err = fmt.Errorf("output directory %s is not empty: a revision's archives are never overwritten", dir)
		return err
	}
	return nil
}

// openRevision resolves o.revision in the caller's repository and sets up a
// repository in scratch that borrows its objects. zip.CreateFromVCS reads no
// linked worktree, and a clone would miss a shallow checkout's commit; this
// reads either, whatever attributes, hooks or partial-clone remote the
// caller's repository configures.
func openRevision(ctx context.Context, o options, scratch string) (revisionTree, error) {
	root, err := filepath.Abs(o.repoRoot)
	if err != nil {
		return revisionTree{}, err
	}
	caller := repository{dir: root, timeout: o.gitTimeout}
	err = checkWorktreeRoot(ctx, caller)
	if err != nil {
		return revisionTree{}, err
	}
	commit, err := caller.gitLine(ctx, "rev-parse", "--verify", o.revision+"^{commit}")
	if err != nil {
		return revisionTree{}, err
	}
	// CreateFromVCS compares the repository's path with the one git reports,
	// which has no symlinks.
	resolved, err := filepath.EvalSymlinks(scratch)
	if err != nil {
		return revisionTree{}, err
	}
	objects := repository{dir: resolved, timeout: o.gitTimeout}
	err = borrowObjects(ctx, objects, caller)
	if err != nil {
		return revisionTree{}, err
	}
	tree, err := objects.gitLine(ctx, "rev-parse", commit+"^{tree}")
	if err != nil {
		return revisionTree{}, err
	}
	stamp, err := objects.gitLine(ctx, "rev-list", "--max-count=1", "--no-commit-header", "--format=%ct", commit)
	if err != nil {
		return revisionTree{}, err
	}
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		err = fmt.Errorf("reading the commit time of %s: %w", commit, err)
		return revisionTree{}, err
	}
	committed := time.Unix(seconds, 0).UTC()
	src := revisionTree{root: root, objects: objects, commit: commit, tree: tree, committed: committed}
	return src, nil
}

// checkWorktreeRoot refuses a directory below the root: module directories
// are relative to it, so each would name another directory.
func checkWorktreeRoot(ctx context.Context, repo repository) error {
	top, err := repo.gitLine(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	want, err := os.Stat(top)
	if err != nil {
		return err
	}
	got, err := os.Stat(repo.dir)
	if err != nil {
		return err
	}
	if !os.SameFile(want, got) {
		err = fmt.Errorf("-repo-root %s is not the Git worktree root, %s", repo.dir, top)
		return err
	}
	return nil
}

// borrowObjects makes repo an empty repository that finds lender's objects
// and ends its history where lender's does.
func borrowObjects(ctx context.Context, repo, lender repository) error {
	format, err := lender.gitLine(ctx, "rev-parse", "--show-object-format")
	if err != nil {
		return err
	}
	objects, err := lender.gitLine(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return err
	}
	files := map[string]string{
		"objects/info/alternates": objects + "\n",
		// The go command turns these attributes off for the archives it makes
		// of a tag, and zip.CreateFromVCS does not.
		"info/attributes": "* -export-subst -export-ignore\n",
	}
	// A shallow clone has none of its boundary commits' parents. Without the
	// boundary, git here reads a commit's parents and fails on the first one
	// it doesn't have.
	shallow, err := lender.gitLine(ctx, "rev-parse", "--path-format=absolute", "--git-path", "shallow")
	if err != nil {
		return err
	}
	boundary, err := os.ReadFile(shallow)
	switch {
	case err == nil:
		files["shallow"] = string(boundary)
	case errors.Is(err, fs.ErrNotExist):
		// A complete history: every commit's parents are present.
	default:
		return err
	}
	_, err = repo.git(ctx, "init", "--quiet", "--template=", "--object-format="+format)
	if err != nil {
		return err
	}
	gitDir := filepath.Join(repo.dir, ".git")
	for name, content := range files {
		file := filepath.Join(gitDir, filepath.FromSlash(name))
		err = os.MkdirAll(filepath.Dir(file), 0o755)
		if err != nil {
			return err
		}
		err = os.WriteFile(file, []byte(content), 0o644)
		if err != nil {
			return err
		}
	}
	return nil
}

// candidates are the modules in o.dirs as the commit has them.
func (t revisionTree) candidates(ctx context.Context, o options) ([]candidate, error) {
	v, err := t.versioning(ctx, o)
	if err != nil {
		return nil, err
	}
	candidates := make([]candidate, 0, len(o.dirs))
	dirOf := make(map[string]string, len(o.dirs))
	for _, dir := range o.dirs {
		c, err := t.candidate(ctx, dir, v)
		if err != nil {
			err = fmt.Errorf("%s: %w", dir, err)
			return nil, err
		}
		other, ok := dirOf[c.mod.Path]
		if ok {
			err = fmt.Errorf("%s: module %s is also in %s", dir, c.mod.Path, other)
			return nil, err
		}
		dirOf[c.mod.Path] = dir
		candidates = append(candidates, c)
	}
	return candidates, nil
}

func (t revisionTree) versioning(ctx context.Context, o options) (versioning, error) {
	if o.version != "" {
		v := versioning{version: o.version}
		return v, nil
	}
	manifest, err := t.inRepository(o.manifest)
	if err != nil {
		return versioning{}, err
	}
	data, err := t.read(ctx, manifest)
	if err != nil {
		return versioning{}, err
	}
	root := path.Dir(manifest)
	v, err := manifestVersioning(data, o.initial, func(key string) string {
		dir := path.Join(root, key)
		return dir
	})
	return v, err
}

func (t revisionTree) candidate(ctx context.Context, dir string, v versioning) (candidate, error) {
	err := checkIndexable(dir)
	if err != nil {
		return candidate{}, err
	}
	rel, err := t.inRepository(dir)
	if err != nil {
		return candidate{}, err
	}
	version, err := v.of(rel)
	if err != nil {
		return candidate{}, err
	}
	gomod, err := t.read(ctx, path.Join(rel, "go.mod"))
	if err != nil {
		return candidate{}, err
	}
	c, err := newCandidate(rel, version, gomod)
	return c, err
}

// inRepository is name, a path relative to the worktree root or an absolute
// one below it, as git names it in a tree.
func (t revisionTree) inRepository(name string) (string, error) {
	if filepath.IsAbs(name) {
		rel, err := filepath.Rel(t.root, name)
		if err != nil {
			return "", err
		}
		name = rel
	}
	clean := path.Clean(filepath.ToSlash(name))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		err := fmt.Errorf("%s is outside the repository at %s", name, t.root)
		return "", err
	}
	return clean, nil
}

// read is the content of the commit's file at name.
func (t revisionTree) read(ctx context.Context, name string) ([]byte, error) {
	data, err := t.objects.git(ctx, "cat-file", "blob", t.commit+":"+name)
	return data, err
}

func (t revisionTree) location(c candidate) string {
	dir := filepath.Join(t.root, filepath.FromSlash(c.dir))
	return dir
}

func (t revisionTree) time() time.Time { return t.committed }

// create archives what the go command would download for a tag at the commit,
// with its go.sum as committed and, for a module without a LICENSE, the
// repository root's.
func (t revisionTree) create(ctx context.Context, zipPath string, c candidate, _ map[module.Version]bool) error {
	subdir := c.dir
	if subdir == "." {
		subdir = ""
	}
	ctx, cancel := context.WithTimeout(ctx, t.objects.timeout)
	defer cancel()
	created := make(chan error, 1)
	go func() {
		created <- writeFile(zipPath, func(w io.Writer) error {
			err := zip.CreateFromVCS(w, c.mod, t.objects.dir, t.commit, subdir)
			return err
		})
	}()
	// CreateFromVCS runs git without a context. A run that gives up on it
	// returns the error and exits, which ends that git with it.
	select {
	case err := <-created:
		return err
	case <-ctx.Done():
		err := fmt.Errorf("git archive, given %s: %w", t.objects.timeout, ctx.Err())
		return err
	}
}
