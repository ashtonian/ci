# doccheck

Holds the Markdown of every module of a Go repository, those the workspace uses and those kept out of it, to the code it documents, and the modules' Go comments to whole sentences. A renamed or removed API, a moved guide section, a file a code map still lists, or a sentence left broken where a reference was cut from a comment fails CI instead of surviving in prose.

It is a command, installed and pinned by the repository that runs it:

<!-- x-release-please-start-version -->
```bash
go run github.com/ashtonian/ci/doccheck@v0.2.0 -root . -allow .doccheck.json
```
<!-- x-release-please-end -->

The repository under check owns its configuration: the root and the allow list are flags, never inferred from where the tool is installed.

## What it checks

For every module the root's `go.work` uses, and every other `go.mod` in the repository outside hidden, `_`-prefixed, `testdata`, `vendor` and `node_modules` directories (an example or a tool kept out of the workspace for its own dependency graph, found by the walk so the list cannot drift), over its Markdown (every `.md` file in its tree but changelogs, outside `testdata`, `node_modules` and the trees of nested modules) and, for comment sentences, its Go files:

| Check | Rule |
|---|---|
| Identifiers | Each code span's Go identifiers resolve against the module's exported API, read from its non-test Go files under every build constraint: `pkg.Name` where `pkg` names an importable package of the module, `pkg.Type.Member` and `Type.Member` (a method or field, declared or promoted through an embedded type, which may be another module's of the repository, found by the embedding file's import path; `Type[T]` as written for a generic type) where `Type` is a type it declares, and a functional option, `With` and the rest of its name, named on its own, which may be any module's: a provider's guide names the options of the module it plugs into. `Name*` names a family by its prefix. A qualifier naming no package of the module, or a module package named like a library one of its packages imports (a `msgpack` codec over a msgpack library), is not checked. Fenced code blocks are not read here: a module that opts in has the Go block check hold its Go blocks to the code. |
| Links | Each relative link and reference definition outside code names a file or directory in the repository, and its fragment, into Markdown, names a heading (by GitHub's anchor: the heading's text lowercased, punctuation dropped, spaces as hyphens, `-1`, `-2` for repeats) or an `<a id>` / `<a name>` anchor. Absolute URLs are not fetched. |
| Code maps | In a table under a heading containing "Code map" or "Key files", each first-cell code span with a file extension or a slash is a path, relative to the Markdown file's directory or, for a guide that maps its module, to the module's: it names a file or directory, or is a pattern that matches one. |
| Comment sentences | No line comment of a Go file, tests included, opens on a `.`, `,`, `;` or `:` standing alone (followed by a space or nothing) or ends in a space and a full stop: what removing a reference from the middle of a sentence leaves. A line indented past the comment's first space is code, as in a doc comment's code block, and a line may open on a file suffix or a path (`.json`, `..data`). Files with a `// Code generated … DO NOT EDIT.` header and `/* */` comments are not read. |
| Files listed (opt-in) | Each non-test Go file that declares something is listed by its package's code map: the nearest README, from its directory up to the module's, that has one. A directory entry lists every file under it. A file holding only the package comment (`doc.go`) needs no row. |
| Exports named (opt-in) | Each exported top-level name of an importable package (not `main`, not under `internal/`) appears in a code span or code block of the module's Markdown, or belongs to a family a span names by its prefix. |
| Options tabled (opt-in) | Each option of an importable package (an exported function returning, or a variable of, a type named `…Option`) is named in a table row outside a code map: an option table, or a row linking to the guide that holds one. |
| Go blocks (opt-in) | Each fenced code block whose info string is `go`, read with its fence's indentation removed (a block in a list item), is code the build compiles. One that opens on a package clause is one of the module's Go files verbatim, surrounding blank lines aside, so the program a reader copies is the one the build compiles. Any other is a run of whole lines of one of the module's Go files, tests included, each behind one common run of tabs, so an excerpt of an example keeps its relative indentation. An `<!-- excerpt: path -->` comment as the last line before the fence that is not blank holds the block to that file instead, relative to the Markdown file, which may be another module's: a guide quoting a program kept out of the workspace. An excerpt comment no Go block follows is a finding. |

## Configuration

| Flag | Type | Default | Description |
|---|---|---|---|
| `-root` | path | `.` | The repository root. Its `go.work`, when there is one, orders the modules; without one, every module the walk finds is checked |
| `-allow` | path | none | The allow list, a JSON file. Empty allows nothing; a named file that cannot be read or parsed stops the check |
| `-timeout` | duration | `2m` | Bound on the whole check, the `go work edit -json` it runs included |

The allow list is keyed by module directory, `.` for a module at the root:

```json
{
  "store": {
    "reverse": true,
    "identifiers": {"pkg.Name": "why the prose may name what the module does not declare"},
    "unlisted_files": {"store/x/*.go": "why no code map lists these"},
    "unnamed_exports": {"filter.Legacy*": "why no Markdown names these"},
    "untabled_options": {"filter.WithLegacy": "why no table row names it"},
    "go_blocks": true,
    "unchecked_go_blocks": {"store/README.md#quick-start": "why the block is not the module's code"}
  }
}
```

`reverse` opts a module into the three reverse checks, and `go_blocks` into the Go block check. Keys are exact or `path.Match` patterns: references as the code span writes them, files from the repository root, exports as `package.Name`, and Go blocks as `path#anchor`, the Markdown file from the repository root and the anchor of the heading the block sits under (`path#` for a block above every heading). Every entry needs a reason, and an entry that matches nothing is a finding, so the list only shrinks as the documentation catches up. Unknown members and a name that is no module of the repository are refused.

## External dependencies

The Go toolchain, for `go work edit -json` when the root has a `go.work`. The tool itself uses the standard library only; its tests use testify.

## Build, run and test

From the repository root:

```bash
make lint test MODULES=doccheck        # tidy, vet, go fix -diff, staticcheck, golangci-lint (every issue), race tests
make docs-check                        # the check, built from this checkout, over this repository
cd doccheck && GOWORK=off go test -race ./...
```

Installed, it runs outside the module under check (`go run module@version` ignores the caller's workspace) and reads the root's `go.work` explicitly. A consumer pins the version in one place, a Make variable, and passes `-root` and `-allow`:

<!-- x-release-please-start-version -->
```make
DOCCHECK := go run github.com/ashtonian/ci/doccheck@v0.2.0

docs-check:
	$(DOCCHECK) -root . -allow .doccheck.json
```
<!-- x-release-please-end -->

## Operations

It prints one finding per line, `path:line: message` (or `path: message` for a file, a package or the allow list), and exits 1 when there is any, 2 when it cannot run.

- `X names nothing M declares`: rename the reference to the identifier's current name, or drop it. If the prose deliberately names something the module does not declare, allow it with the reason.
- `link …: … does not exist` / `has no heading or anchor`: the target or its heading moved. Anchors are GitHub's slugs; check the target heading's exact text.
- `code map entry …: no such file`: the file was renamed, split or removed; update the row.
- `… code map does not list it` / `no README code map covers its directory`: add a row naming the file to the nearest README's code map.
- `… is exported and no Markdown names it`: name it in the package's README, or in a guide; or allow it with the reason no reader needs it.
- `… is an option no table row names`: add a row to the option table its builder's guide holds, or a link row to that guide.
- `a comment line opens on … ` / `ends in a lone full stop`: a piece of the sentence was cut; rewrite the sentence whole, joining the line to the one before it or saying what the cut reference said.
- `the Go block is no run of whole lines of …`: the code the block shows changed, or was never compiled. Copy the block from the code again, or move the snippet into an example so the build compiles it. A block that is deliberately not the module's code, such as a program another check runs from a release archive, gets an `unchecked_go_blocks` entry with that reason.
- `the Go program is not … verbatim`: the program file and the Markdown differ; copy one into the other whole.
- `the excerpt comment names …, which is no Go file of the repository`: the path is relative to the Markdown file's directory; correct it to the Go file the block is taken from.
- `an excerpt comment no Go block follows`: the comment must be the last line before a `go` fence that is not blank; move it, or delete it.
- `entry … matches nothing; remove it`: the documentation caught up; delete the allow entry.

A run over the whole repository parses every module's Go files once and every Markdown file once: seconds, growing linearly with the tree. The Go block check reads each Go file once more and indexes its lines by their text, so placing a block costs one lookup per file of its module.

## Security

It reads the repository and runs `go work edit -json`; it writes nothing, opens no network connection and fetches no link.

## Code map

| File | Responsibility |
|---|---|
| `main.go` | Flags, exit status |
| `check.go` | Module discovery, the checks, the allow list, findings |
| `api.go` | A module's exported API from its Go files: declarations, members, embedding, imports |
| `comments.go` | The comment-sentence check, over each Go file's line comments |
| `goblocks.go` | The Go block check: programs as whole files, snippets as runs of lines, excerpt comments, each Go file's line index |
| `markdown.go` | The Markdown a check reads: code spans, links, headings and their anchors, tables by section, Go blocks and their excerpt comments |
| `check_test.go` | Each check on a fixture workspace; anchors and code spans |
