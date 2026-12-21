# modarchive

`modarchive` writes module directories as a file-based Go module proxy, so a
release check can build each published module the way a fresh consumer would:
outside the workspace, through `GOPROXY`, at the version the release will
publish. Each archive is made with `golang.org/x/mod/zip`, so module
boundaries, file selection and size limits are the go command's own. Before
writing an archive, the tool refuses one that would publish internal planning
documents.

It reads the modules from one of two sources:

- **The working tree**, by default: the source as it is now, uncommitted
  edits included, for a check that runs before the commit.
- **One Git revision**, with `-revision`: exactly what the go command would
  download for a tag at that commit, with a receipt of every archive's
  checksums and files, for a check whose result stands for the commit.

It is a command, run by a repository's release checks at a pinned version.
The repository owns its policy: which modules to archive, in what order, and
the version or manifest they are versioned by are arguments, never inferred
from where the tool is installed.

## Usage

<!-- x-release-please-start-version -->
```sh
go run github.com/ashtonian/ci/modarchive@v0.2.0 -out "$tmp/proxy" \
  -manifest "$repo_root/.release-please-manifest.json" \
  "$repo_root/lib" "$repo_root/lib/plugin"
```

To archive a commit, whatever the checkout holds, at a version given here:

```sh
go run github.com/ashtonian/ci/modarchive@v0.2.0 -out "$tmp/proxy" \
  -version v0.2.0 -repo-root "$repo_root" -revision "$(git rev-parse HEAD)" \
  lib lib/plugin
```
<!-- x-release-please-end -->

Then point the consumer build at the proxy, ahead of the real one:

```sh
GOWORK=off GOFLAGS=-mod=mod GONOSUMDB=example.com/lib \
  GOPROXY="file://$tmp/proxy,$(go env GOPROXY)" go build ./...
```

A consumer pins the version in one place, a Make variable its release
scripts read, so every script archives with the same build of the tool.

An archive's checksum can differ from an existing tag's of the same version,
so callers exempt the archived modules from the checksum database with
`GONOSUMDB`.

A working-tree run archives each module at the version
release-please last published, so a `go.sum` line another module records
for that version (as `go mod tidy` does outside the workspace) would refuse
the candidate archive. Each archive's `go.sum` therefore leaves out the
sums of the modules the same run archives, at the versions it archives them
at (see [Outputs](#outputs)). A caller that tidies a module and compares its
`go.sum` with the source's still leaves those modules out of both, since
tidy records the candidates' own sums.

A revision's archives keep their `go.sum` as committed, since a tag would
publish it so. If one records a sum for a module of the same run, at the
version the run archives it at, that is not the archive's, the run fails: the
release would fail its consumers on the same mismatch.

## Configuration

| Flag | Type | Default | Description |
|---|---|---|---|
| `-out` | path | — (required) | Proxy directory to write. Created if missing. From the working tree, files for the same module and version are replaced; with `-revision` the directory must be empty. |
| `-manifest` | path | — (this or `-version`) | The release-please manifest. Each module directory is looked up by its path relative to the manifest's directory, for example `lib/plugin`. With `-revision` it is read at the revision. |
| `-version` | canonical semver | — (this or `-manifest`) | The version every module is archived at. |
| `-initial-version` | canonical semver | `v0.1.0` | The version written for a module whose manifest entry is `0.0.0`, the bootstrap marker before its first release. |
| `-repo-root` | path | — (with `-revision`) | The root of the Git worktree, main or linked, that `-revision` is read from. |
| `-revision` | Git revision | — (the working tree) | The commit to archive, in any form `git rev-parse` accepts. |
| `-git-timeout` | duration | `30s` | Deadline for each `git` command the tool runs. |
| `-private` | bool | `false` | The modules are not public: archive them without a `LICENSE` and with internal planning documents, instead of refusing (see [Security](#security)). |
| `MODULE_DIR ...` | paths | — (at least one) | Module roots to archive, in order. |

With `-revision`, `MODULE_DIR` and `-manifest` are relative to `-repo-root`,
or absolute paths below it; otherwise they are relative to the current
directory.

The tool takes no configuration from environment variables. `git` comes from
`PATH`, and runs with `LC_ALL=C` so its diagnostics are matched independent of
locale. `GIT_DIR` and the other variables a Git hook sets to name its own
repository are ignored: the directories given decide which repository is
read.

## Inputs

Each module directory needs:

- a `go.mod` with a module path and no `replace` directives (a published
  module must resolve without them; use `go.work` for local development);
- unless `-private`, a non-empty `LICENSE`: its own, or with `-revision` the
  repository root's, which the go command adds to a module without one;
- with `-manifest`, an entry in it.

### The working tree

Inside a Git working tree, the archive holds the files Git lists as tracked
or untracked-but-not-ignored, with their current, possibly uncommitted,
contents: ignored build output is left out, as a tagged release would leave
it out. A tracked file deleted from the working tree is omitted, and so is
any file beneath a directory that has been replaced by a symlink; the tool
never reads through a symlinked directory into another tree. Outside a Git
repository it archives the directory with `zip.CreateFromDir`. Either way,
nested modules (directories with their own `go.mod`) and `vendor` content
follow the go command's rules.

### A revision

Everything comes from the commit: the files, each `go.mod` and the manifest.
Modified, staged and untracked files change nothing, and the checkout and its
repository are only read. A linked worktree and a shallow clone work as an
ordinary checkout does, as long as the commit's own objects are present; a
partial clone's missing ones are never fetched.

As when the go command archives a tag, `export-ignore` and `export-subst`
attributes have no effect.

## Outputs

For each module, under `-out`:

| File | Content |
|---|---|
| `<escaped module path>/@v/<version>.zip` | The module archive. With `-revision`, its content is the commit's. From the working tree, its `go.sum` is the source's without the lines for the modules this run archives at the versions it archives them at; their other versions' lines, and every other module's, stay. An archive whose `go.sum` has none of those lines holds the source's file as it is |
| `<escaped module path>/@v/<version>.mod` | The module's `go.mod`, verbatim |
| `<escaped module path>/@v/<version>.info` | `{"Version": "<version>", "Time": "<time, UTC>"}`: the commit's time with `-revision`, otherwise the current time |
| `<escaped module path>/@v/list` | `<version>`; the proxy serves only the version this run wrote |
| `manifest.json` | With `-revision` only: the receipt, below |

Module paths are escaped as `GOPROXY` requires (`module.EscapePath`:
uppercase letters become `!` plus the lowercase letter).

On standard output, one line per module, tab-separated: module path,
version, absolute source directory. Release scripts read the candidate
versions from it, for example with
`awk -F '\t' '$1 == module { print $2 }'`.

The receipt records what a revision's run archived. It is written last, so an
output directory without one is an unfinished run's. Two runs of one Go
version over the same commit and arguments write the same receipt.

```json
{
  "schema_version": 1,
  "revision": "<commit>",
  "tree": "<the commit's tree>",
  "go_version": "<the Go version that built modarchive>",
  "modules": [
    {
      "path": "example.com/lib/plugin",
      "directory": "lib/plugin",
      "version": "v0.4.0",
      "mod_sha256": "<hex SHA-256 of the .mod file>",
      "go_mod_sum": "h1:<the module's /go.mod line in a go.sum>",
      "zip_sha256": "<hex SHA-256 of the .zip file>",
      "sum": "h1:<the module's line in a go.sum>",
      "files": [{"path": "LICENSE", "sha256": "<hex SHA-256>", "size": 1069}]
    }
  ]
}
```

`modules` is in argument order, `directory` is relative to the repository
root, and `files` is sorted by path. `schema_version` rises when a field
changes meaning or goes away.

Exit status is 0 on success. On the first failure the tool prints
`modarchive: <error>` to standard error and exits 1. An archive it could
not finish, or that failed the content check, is removed; archives written
before the failure remain.

## API / Interfaces

A command-line interface only; the package is `main`. The output layout is
the file-based module proxy protocol (`go help goproxy`), plus the receipt of
a revision's run.

## Build / Run / Test

From the repository root, `make lint test MODULES=modarchive` runs, with
`GOWORK=off`, `go mod tidy -diff`, `go vet`, `go fix -diff`, staticcheck,
golangci-lint with the repository's configuration over every issue, and the
race-enabled tests. From this directory:

```sh
GOWORK=off go test -race ./...
```

The tests are untagged and build fixture modules and repositories under
`t.TempDir()`. They need `git` and `go` on `PATH`, and no network: one compares
a revision's archives with what `go mod download` makes of the same commit's
tags, read from the fixture repository.

## Operations

A one-shot command: no service, health endpoint or metrics. SIGINT and
SIGTERM cancel its context, which stops a running `git` command; that
module's unfinished archive is removed. Each `git` command has the
`-git-timeout` deadline. Callers write to a fresh `mktemp -d` directory and
delete it on exit, so proxy trees do not accumulate. A revision's run keeps a
small repository of its own in the system's temporary directory, which borrows
the caller's objects rather than copying them, and removes it when it ends.

Archive sizes are bounded by `golang.org/x/mod/zip`: at most 500 MiB for
the archive and for its uncompressed contents, and 16 MiB each for `go.mod`
and `LICENSE`. The content check reads each `.go`, `.md` and `.txt` file of
the finished archive into memory, one at a time.

| Error | Cause | Fix |
|---|---|---|
| `no release-please manifest entry` | The directory's path relative to the manifest is not a key in it | Add the module to the release-please config and manifest, or pass the right directory |
| `published module must not contain replace directives` | `go.mod` has a `replace` | Remove it; use `go.work` for local development |
| `published module has no LICENSE` / `published module's LICENSE is empty` | No usable `LICENSE` in the module root, or Git ignores it; at a revision, none at the repository root either | Copy the repository `LICENSE` into the module; for a module that is not public, pass `-private` |
| `pass exactly one of -manifest and -version` / `pass -repo-root and -revision together` | The flags do not say what to archive | Give the missing flag, or drop the extra one |
| `output directory … is not empty` | `-out` of a `-revision` run holds files, perhaps another run's | Pass a fresh directory |
| `-repo-root … is not the Git worktree root, …` | The path is a directory inside the worktree | Pass the root the message names |
| `… is outside the repository at …` | A module directory or `-manifest` leaves `-repo-root` | Pass a path below the root |
| `git cat-file: … does not exist in …` | The revision has no such `go.mod` or manifest | Check the directory, and that the file is committed |
| `git rev-parse: … Needed a single revision` | `-revision` names no commit the checkout has | Fetch it; a shallow clone holds only the commits it was given |
| `module … is also in …` | Two module directories declare one module path | Drop one |
| `go.sum records … as …, but this revision archives it as …` | A module's `go.sum` was not updated for a module released with it | Record the archived sum, which the receipt of a run over that module alone gives, and commit |
| `git …, given 30s: context deadline exceeded` | `git` took longer than `-git-timeout` | Raise it for a very large repository; otherwise look for a stalled disk |
| `<file>: internal planning artifact in published module` | A file at a reserved internal-document location (see Security) | Move it out of the module |
| `<file>: internal RFC reference in published module` | A `.go`, `.md` or `.txt` file mentions a zero-padded `RFC-0xxx` design document | Remove the reference; IETF RFCs such as RFC 9110 are allowed |
| `identify archive working tree: …` | `git rev-parse` failed for a reason other than "not a git repository" | Check that `git` is on `PATH` and the directory is readable |
| `archive source is not a Git working tree` | The directory is inside a `.git` directory or a bare repository | Pass the module's working-tree directory |
| `initial version … is not a canonical semantic version` / `version … is not a canonical semantic version` / `version … is not canonical` | `-initial-version`, `-version` or a manifest version is not of the form `v1.2.3` | Fix the flag or the manifest entry |
| An error naming a file, from `golang.org/x/mod/zip` | A file name the module zip format refuses, a case-insensitive name collision, or a size limit | Rename or remove the file |

## Security

The tool reads only the module directories it is given, or the commit it is
given, never follows a symlinked directory, and writes only under `-out` and
its own temporary directory. It runs `git` locally and makes no network
requests. A revision is read through a repository of the tool's own that has
only the caller's objects and, in a shallow clone, the commits its history
ends at, so the caller's attributes, hooks and remotes have no part in it.

It keeps internal planning material out of published modules by refusing
the archive rather than filtering it, so a release never differs silently
from its source. The one difference it makes is the `go.sum` lines
for the modules a working-tree run archives (see [Outputs](#outputs)), which
stand for a published release of the very version the candidate replaces; at the real
release those modules move to their next version, so no `go.sum` names
it. Refused paths are any component named `.llm`,
`.claude`, `.codex`, `_review` or `_reviews`; anything under `docs/spec/`,
`docs/plans/`, `docs/reports/`, `docs/reviews/`, `docs/audits/`,
`docs/adoption/` or `docs/promotion/`; files named `audit.md`,
`audit-report.md`, `report.md`, `review.md`, `final-review.md`,
`implementation-plan.md`, `reflection-consolidation.md`, `promotion.md` or
`promotion-checklist.md`; and file names or `.go`, `.md` and `.txt` contents
containing a zero-padded internal RFC identifier (`RFC-0001`). Matching is
case-insensitive. The check runs on the finished archive, after nested
modules are excluded, so a nested module's documents are checked when that
module is archived.

`-private` turns that check and the `LICENSE` check off, for a repository
whose modules only its own organization can download. Never pass it for a
public module.

## External Dependencies

- `golang.org/x/mod` — `modfile` parsing, module path and version checks,
  path escaping, `zip` creation and the `go.sum` hash. Pinned in `go.mod`.
- `git` on `PATH`, when a module directory is inside a working tree, and for
  `-revision`, which needs Git 2.33 or later.

## Code Map

| File | Responsibility |
|---|---|
| `main.go` | Flags, version choice, the candidate checks, the proxy files and the index |
| `worktree.go` | The working tree as a source: tracked and unignored files, symlinked directories skipped |
| `revision.go` | A commit as a source: the repository that borrows its objects, its modules and manifest |
| `receipt.go` | The receipt of a revision's run |
| `git.go` | Running `git` under a deadline |
| `content.go` | The published-content check on the finished archive |
| `sums.go` | The archived modules' sums in each archive's `go.sum`: left out of a working tree's, checked in a revision's |
| `main_test.go`, `worktree_test.go` | Fixture-module tests of archiving, refusal, file selection and the archived modules' sums |
| `revision_test.go` | Fixture-repository tests of revisions: parity with the go command, checkout kinds, the receipt and refusals |
