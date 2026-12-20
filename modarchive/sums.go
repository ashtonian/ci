package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/mod/module"
)

// goModSuffix ends the version of a go.sum line that sums only a go.mod.
const goModSuffix = "/go.mod"

// parseSum splits a go.sum line into its module, with the version as the line
// has it, and its hash; ok is false for a line that is not a sum.
func parseSum(line []byte) (mod module.Version, hash string, ok bool) {
	fields := strings.Fields(string(line))
	if len(fields) != 3 {
		return module.Version{}, "", false
	}
	mod = module.Version{Path: fields[0], Version: fields[1]}
	hash = fields[2]
	return mod, hash, true
}

// checkRecordedSums refuses c's archive under out when its go.sum records a
// sum one of modules, the archives of the same revision, does not have. A
// consumer of both would fail on it as a checksum mismatch, and a revision's
// archive cannot leave the line out as a working tree's does.
func checkRecordedSums(out string, c candidate, modules []receiptModule) error {
	want := make(map[module.Version]string, 2*len(modules))
	for _, m := range modules {
		want[module.Version{Path: m.Path, Version: m.Version}] = m.Sum
		want[module.Version{Path: m.Path, Version: m.Version + goModSuffix}] = m.GoModSum
	}
	zipPath, err := zipPathOf(out, c.mod)
	if err != nil {
		return err
	}
	sums, err := readArchived(zipPath, archivePrefix(c.mod)+"go.sum")
	if err != nil {
		return err
	}
	for line := range bytes.Lines(sums) {
		mod, hash, ok := parseSum(line)
		if !ok {
			continue
		}
		archived, ok := want[mod]
		if ok && archived != hash {
			err = fmt.Errorf("go.sum records %s %s as %s, but this revision archives it as %s", mod.Path, mod.Version, hash, archived)
			return err
		}
	}
	return nil
}

// dropArchivedSums leaves out of the go.sum in the archive at zipPath, of
// module m, the sums of the modules this run archives at the versions it
// archives them at. A run archives modules at the version release-please
// last published, whose contents the working tree has since changed, so
// such a sum, which go mod tidy records outside the workspace, would refuse
// the candidate archive as a checksum mismatch, in a consumer's build or a
// test that copies the module's go.sum. At the real release the modules
// move to their next version together, so no go.sum names that version.
// An archive whose go.sum names none of them is left as it is.
func dropArchivedSums(zipPath string, m module.Version, archived map[module.Version]bool) (err error) {
	name := archivePrefix(m) + "go.sum"
	z, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, z.Close()) }()
	data, err := readEntry(z, name)
	if err != nil {
		return err
	}
	kept, dropped := withoutArchivedSums(data, archived)
	if !dropped {
		return nil
	}
	rewritten := zipPath + ".sums"
	err = rewriteArchive(rewritten, z.File, name, kept)
	if err != nil {
		return err
	}
	err = os.Rename(rewritten, zipPath)
	if err != nil {
		err = errors.Join(err, os.Remove(rewritten))
		return err
	}
	return nil
}

// withoutArchivedSums is sums without the lines of archived modules at their
// archived versions, and whether it left any out. A line it cannot read as
// a sum stays, for the go command to judge.
func withoutArchivedSums(sums []byte, archived map[module.Version]bool) ([]byte, bool) {
	var kept bytes.Buffer
	dropped := false
	for line := range bytes.Lines(sums) {
		mod, _, ok := parseSum(line)
		mod.Version = strings.TrimSuffix(mod.Version, goModSuffix)
		if ok && archived[mod] {
			dropped = true
			continue
		}
		kept.Write(line)
	}
	data := kept.Bytes()
	return data, dropped
}

// rewriteArchive writes files to a new archive at path as they are, but for
// the one named name, which holds data; on failure it removes the archive.
func rewriteArchive(path string, files []*zip.File, name string, data []byte) (err error) {
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, out.Close())
		if err != nil {
			err = errors.Join(err, os.Remove(path))
		}
	}()
	w := zip.NewWriter(out)
	for _, f := range files {
		if f.Name == name {
			err = writeArchiveFile(w, name, data)
		} else {
			err = w.Copy(f)
		}
		if err != nil {
			return err
		}
	}
	err = w.Close()
	return err
}

func writeArchiveFile(w *zip.Writer, name string, data []byte) error {
	fw, err := w.Create(name)
	if err != nil {
		return err
	}
	_, err = fw.Write(data)
	return err
}
