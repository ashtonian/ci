package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// goSource is one Go file as the Go block check reads it.
type goSource struct {
	text  string // the whole file, surrounding blank lines removed
	lines []string
	// index holds, for each line's text behind its tabs, the lines that
	// have it, so finding where a block starts is a lookup, not a scan.
	index map[string][]int
}

// goSources reads each Go file once, for its module and for every excerpt
// comment that names it from another module's Markdown.
type goSources struct {
	root  string
	files map[string]*goSource
}

func newGoSources(root string) *goSources {
	sources := &goSources{root: root, files: map[string]*goSource{}}
	return sources
}

func (s *goSources) get(rel string) (*goSource, error) {
	source, ok := s.files[rel]
	if ok {
		return source, nil
	}
	data, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(rel)))
	if err != nil {
		err = fmt.Errorf("reading %s: %w", rel, err)
		return nil, err
	}
	text := string(data)
	lines := strings.Split(text, "\n")
	index := map[string][]int{}
	for i, line := range lines {
		key := strings.TrimLeft(line, "\t")
		if key != "" {
			index[key] = append(index[key], i)
		}
	}
	source = &goSource{text: strings.TrimSpace(text), lines: lines, index: index}
	s.files[rel] = source
	return source, nil
}

// holds reports whether the source has block as its whole text, for a
// program, or as a run of whole lines behind one common run of tabs.
func (s *goSource) holds(block []string, program bool) bool {
	if program {
		whole := strings.TrimSpace(strings.Join(block, "\n")) == s.text
		return whole
	}
	first := -1
	for i, line := range block {
		if line != "" {
			first = i
			break
		}
	}
	if first < 0 {
		return false
	}
	key := strings.TrimLeft(block[first], "\t")
	for _, at := range s.index[key] {
		start := at - first
		end := start + len(block)
		if start < 0 || end > len(s.lines) {
			continue
		}
		if indentedLines(s.lines[start:end], block) {
			return true
		}
	}
	return false
}

// indentedLines reports whether each of lines is the matching line of block
// behind one common run of tabs; blank lines match blank lines.
func indentedLines(lines, block []string) bool {
	indent := ""
	measured := false
	for i, want := range block {
		got := lines[i]
		if want == "" {
			if got != "" {
				return false
			}
			continue
		}
		if measured {
			if got != indent+want {
				return false
			}
			continue
		}
		prefix, ok := strings.CutSuffix(got, want)
		tabs := strings.Trim(prefix, "\t")
		if !ok || tabs != "" {
			return false
		}
		indent = prefix
		measured = true
	}
	return measured
}

// isProgram reports whether a block is a whole Go file: its first line that
// is not blank is a package clause.
func isProgram(block []string) bool {
	for _, line := range block {
		if line == "" {
			continue
		}
		program := strings.HasPrefix(line, "package ")
		return program
	}
	return false
}

// checkGoBlocks holds each Go block of the module's Markdown to code the
// build compiles. A block that opens on a package clause is one of the
// module's Go files verbatim; any other is a run of whole lines of one,
// behind one common run of tabs. A block under an excerpt comment is held
// to the file the comment names instead, relative to the Markdown file,
// which may be another module's. A block the allow list names, by its
// Markdown file and the anchor of the heading it sits under, is not held.
func (m *module) checkGoBlocks(sources *goSources) ([]finding, error) {
	var out []finding
	for _, doc := range m.docs {
		for _, line := range doc.strayExcerpts {
			out = append(out, finding{path: doc.path, line: line, msg: "an excerpt comment no Go block follows"})
		}
		for _, block := range doc.goBlocks {
			blockFindings, err := m.checkGoBlock(sources, doc, block)
			if err != nil {
				return nil, err
			}
			out = append(out, blockFindings...)
		}
	}
	return out, nil
}

func (m *module) checkGoBlock(sources *goSources, doc *mdDoc, block mdGoBlock) ([]finding, error) {
	program := isProgram(block.lines)
	candidates := m.goFiles
	want := "a Go file of " + m.label()
	if block.excerpt != "" {
		target, found := excerptTarget(sources.root, doc.path, block.excerpt)
		if !found {
			msg := fmt.Sprintf("the excerpt comment names %s, which is no Go file of the repository", block.excerpt)
			unnamed := []finding{{path: doc.path, line: block.line, msg: msg}}
			return unnamed, nil
		}
		candidates = []string{target}
		want = block.excerpt
	}
	for _, rel := range candidates {
		source, err := sources.get(rel)
		if err != nil {
			return nil, err
		}
		if source.holds(block.lines, program) {
			return nil, nil
		}
	}
	key := doc.path + "#" + block.anchor
	if m.allowed("unchecked_go_blocks", m.allow.UncheckedGoBlocks, key) {
		return nil, nil
	}
	msg := fmt.Sprintf("the Go block is no run of whole lines of %s; copy it from the code it shows", want)
	if program {
		msg = fmt.Sprintf("the Go program is not %s verbatim; copy the file into the Markdown", want)
	}
	unmatched := []finding{{path: doc.path, line: block.line, msg: msg}}
	return unmatched, nil
}

// excerptTarget resolves an excerpt comment's path, relative to the
// Markdown file at docPath, to a Go file of the repository, from its root.
func excerptTarget(root, docPath, excerpt string) (string, bool) {
	target := path.Join(path.Dir(docPath), excerpt)
	outside := target == ".." || strings.HasPrefix(target, "../")
	goFile := path.Ext(target) == ".go"
	if outside || !goFile {
		return "", false
	}
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(target)))
	if err != nil {
		return "", false
	}
	regular := info.Mode().IsRegular()
	if !regular {
		return "", false
	}
	return target, true
}
