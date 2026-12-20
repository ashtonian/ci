package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/mod/module"
	"golang.org/x/mod/sumdb/dirhash"
)

const (
	receiptName   = "manifest.json"
	receiptSchema = 1
)

// A receipt records what a revision run archived.
type receipt struct {
	Schema   int             `json:"schema_version"`
	Revision string          `json:"revision"`
	Tree     string          `json:"tree"`
	Go       string          `json:"go_version"`
	Modules  []receiptModule `json:"modules"`
}

// A receiptModule is one archive. Sum and GoModSum are the go.sum lines a
// consumer records for it.
type receiptModule struct {
	Path      string        `json:"path"`
	Directory string        `json:"directory"`
	Version   string        `json:"version"`
	ModSHA256 string        `json:"mod_sha256"`
	GoModSum  string        `json:"go_mod_sum"`
	ZipSHA256 string        `json:"zip_sha256"`
	Sum       string        `json:"sum"`
	Files     []receiptFile `json:"files"`
}

type receiptFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   uint64 `json:"size"`
}

// writeReceipt writes the receipt of the archives under out, once their
// go.sum files agree with them.
func writeReceipt(out string, src revisionTree, candidates []candidate) error {
	r := receipt{Schema: receiptSchema, Revision: src.commit, Tree: src.tree, Go: runtime.Version()}
	for _, c := range candidates {
		m, err := newReceiptModule(out, c)
		if err != nil {
			err = fmt.Errorf("%s: %w", src.location(c), err)
			return err
		}
		r.Modules = append(r.Modules, m)
	}
	for _, c := range candidates {
		err := checkRecordedSums(out, c, r.Modules)
		if err != nil {
			err = fmt.Errorf("%s: %w", src.location(c), err)
			return err
		}
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	err = os.WriteFile(filepath.Join(out, receiptName), append(data, '\n'), 0o644)
	return err
}

func newReceiptModule(out string, c candidate) (receiptModule, error) {
	zipPath, err := zipPathOf(out, c.mod)
	if err != nil {
		return receiptModule{}, err
	}
	sum, err := dirhash.HashZip(zipPath, dirhash.DefaultHash)
	if err != nil {
		return receiptModule{}, err
	}
	goModSum, err := dirhash.DefaultHash([]string{"go.mod"}, func(string) (io.ReadCloser, error) {
		gomod := io.NopCloser(bytes.NewReader(c.gomod))
		return gomod, nil
	})
	if err != nil {
		return receiptModule{}, err
	}
	zipDigest, err := fileDigest(zipPath)
	if err != nil {
		return receiptModule{}, err
	}
	modDigest, err := digest(bytes.NewReader(c.gomod))
	if err != nil {
		return receiptModule{}, err
	}
	files, err := receiptFiles(zipPath, archivePrefix(c.mod))
	if err != nil {
		return receiptModule{}, err
	}
	m := receiptModule{
		Path:      c.mod.Path,
		Directory: c.dir,
		Version:   c.mod.Version,
		ModSHA256: modDigest,
		GoModSum:  goModSum,
		ZipSHA256: zipDigest,
		Sum:       sum,
		Files:     files,
	}
	return m, nil
}

// receiptFiles are the files of the archive at zipPath, by path.
func receiptFiles(zipPath, prefix string) (files []receiptFile, err error) {
	z, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, z.Close()) }()
	for _, f := range z.File {
		data, err := readArchiveFile(f)
		if err != nil {
			err = fmt.Errorf("%s: %w", f.Name, err)
			return nil, err
		}
		sum, err := digest(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		name := strings.TrimPrefix(f.Name, prefix)
		files = append(files, receiptFile{Path: name, SHA256: sum, Size: f.UncompressedSize64})
	}
	slices.SortFunc(files, func(a, b receiptFile) int {
		order := strings.Compare(a.Path, b.Path)
		return order
	})
	return files, nil
}

func fileDigest(name string) (sum string, err error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	sum, err = digest(f)
	return sum, err
}

func digest(r io.Reader) (string, error) {
	h := sha256.New()
	_, err := io.Copy(h, r)
	if err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	return sum, nil
}

func zipPathOf(out string, m module.Version) (string, error) {
	dir, err := versionsDir(out, m)
	if err != nil {
		return "", err
	}
	zipPath := filepath.Join(dir, m.Version+".zip")
	return zipPath, nil
}
