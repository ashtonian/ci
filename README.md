# ci

Repository tooling for Go projects: the checks and release helpers a repository runs in its own CI, published as focused Go modules so each consumer pins the version it runs.

| Module | Import path | What it is |
|---|---|---|
| [`gitx`](gitx/README.md) | `github.com/ashtonian/ci/gitx` | A library and two commands: tracked-file listing, the `conflictmarkers` check for leftover merge markers, and the `mergeinserts` Markdown merge driver that keeps both sides' insertions at one point |
| [`doccheck`](doccheck/README.md) | `github.com/ashtonian/ci/doccheck` | A command that holds every module's Markdown to the code it documents: Go identifiers, relative links and anchors, code maps, comment sentences, and opt-in reverse and Go block checks |
| [`modarchive`](modarchive/README.md) | `github.com/ashtonian/ci/modarchive` | A command that writes module directories as a file-based module proxy, so a release check builds each module the way a fresh consumer would |

## Overview

Each module has its own `go.mod`, license, changelog, tags (`gitx/v0.2.0`) and releases, and requires nothing of the others. A consumer installs the one it needs at a pinned version, never from a sibling checkout, and pins it in one place; each module's README shows its current release:

```make
DOCCHECK := go run github.com/ashtonian/ci/doccheck@vX.Y.Z
MODARCHIVE := go run github.com/ashtonian/ci/modarchive@vX.Y.Z
```

The consuming repository owns its policy: doccheck's root and allow list, modarchive's manifest and module directories, gitx's skip and keep rules are arguments it passes. No tool infers its consumer from where it is installed.

The modules' Go floors differ: `gitx` and `modarchive` support Go 1.26.0, `doccheck` Go 1.27.0. CI tests each on its floor and on the newest release.

## Configuration

The tools' own flags are in their READMEs. The Makefile's variables:

| Variable | Type | Default | Description |
|---|---|---|---|
| `MODULES` | list | `gitx doccheck modarchive` | The modules `test`, `lint`, `fix` and `vulncheck` run over |
| `RACE` | flag | `-race` | The race detector flag `test` passes; empty to run without it |
| `LINT_TOOLCHAIN` | path | `tools/lint-toolchain` | The launcher of the golangci-lint release `.lint-toolchain.lock.json` pins |
| `STATICCHECK` | command | staticcheck v0.8.2 on Go 1.27.5 | Pinned with `go run`; 1.27.4 avoids golang/go#82106 |
| `GOFIX` | command | `go fix` on Go 1.27.5 | Its fixers come with the toolchain, so the release is pinned |
| `GOFMT` | path | gofmt of Go 1.27.5 | As `GOFIX` |
| `ACTIONLINT` | command | actionlint v1.7.12 | shellcheck and pyflakes off: neither is pinned |
| `GOVULNCHECK` | command | govulncheck v1.10.0 on Go 1.27.5 | Pinned with `go run` |

`.doccheck.json` is this repository's doccheck allow list: every module opts into the reverse checks, and nothing is allowed.

| Secret | Required | Description |
|---|---|---|
| `RELEASE_PLEASE_TOKEN` | no | A token release-please opens the release PR with, so its pull request run starts. Without it, the release PR is opened with `GITHUB_TOKEN` and its CI is dispatched by hand |

## External dependencies

- The Go toolchain. `gitx` and `doccheck` use the standard library only; `modarchive` uses `golang.org/x/mod`. doccheck's tests use testify.
- `git`, for `gitx` and for `modarchive` inside a working tree.
- The lint toolchain, [`ashtonian/golangci-lint`](https://github.com/ashtonian/golangci-lint), at the release `.lint-toolchain.lock.json` pins, verified by digest.

## API / interfaces

Each module's README is the reference for its API, flags, output and exit status. Versions follow semantic versioning; before v1, a breaking change raises the minor version and the changelog says what changed.

## Build, run and test

```bash
make ci                       # everything CI checks
make test                     # every module's tests under the race detector
make test MODULES=gitx        # one module's
make lint                     # actionlint, gofmt, then per module tidy, vet, go fix -diff, staticcheck, golangci-lint
make fix                      # apply gofmt's and go fix's changes
make docs-check               # doccheck, built from this checkout, over this repository
make vulncheck                # govulncheck over every module
```

Each module builds outside any workspace (`GOWORK=off`): there is no `go.work`, since no module requires another.

## Operations

CI (`.github/workflows/ci.yml`) runs on every pull request and push to main, and weekly for govulncheck:

- `test`: a PR confined to one independent module tests that module. Shared changes, ambiguous diffs, pushes and dispatches test all modules. Each selected module runs on Ubuntu and macOS, on its Go floor and on the newest Go, under the race detector. `GOTOOLCHAIN=local` keeps the floor leg on the floor.
- `lint`: `make lint`, `make docs-check` and `make vulncheck` on Go 1.27.5. The weekly run executes only `make vulncheck`.

Releases (`.github/workflows/release-please.yml`): commits follow Conventional Commits, scoped to the module they change (`fix(gitx): …`). On each push to main release-please opens or updates one release PR covering every module with releasable changes; merging it tags each module (`doccheck/v0.1.1`) and creates its GitHub release, and the version is then installable through the module proxy. Release PRs update each module's `CHANGELOG.md` and the version pins in its README.

A pull request with a releasable change (`feat`, `fix`, a breaking change) is squash-merged, titled with its Conventional Commit. release-please lists every commit main holds, so a merge commit would list the change twice: once for the branch commit and once for the merge.

- A release PR shows no checks: it was opened with `GITHUB_TOKEN`. Run `gh workflow run ci.yml --ref <release branch>`, or set `RELEASE_PLEASE_TOKEN`.
- `go install …@vX.Y.Z` reports an unknown revision just after a release: the proxy has not fetched the tag yet. `GOPROXY=direct go list -m github.com/ashtonian/ci/<module>@vX.Y.Z` fetches it, after which the proxy serves it.
- A floor leg fails on a newer API: the module's `go` directive is its floor. Keep the code within it, or raise the directive in a `feat` commit and the floor in this README.

## Security

The tools read the repository they are pointed at and run `git` and `go` locally; none opens a network connection of its own. The workflows run with `contents: read`, except release-please's job, which needs `contents: write` and `pull-requests: write` to tag releases and open the release PR. Every action is pinned by commit.

Report a vulnerability through GitHub's private vulnerability reporting on this repository.

## Code map

| Path | Responsibility |
|---|---|
| `gitx/` | The gitx module: library, `cmd/conflictmarkers`, `cmd/mergeinserts` |
| `doccheck/` | The doccheck command |
| `modarchive/` | The modarchive command |
| `Makefile` | Test, lint, fix, docs and vulnerability checks over the modules |
| `.doccheck.json` | This repository's doccheck allow list |
| `.lint-toolchain.lock.json` | The pinned lint toolchain release and its manifest digest |
| `tools/lint-toolchain` | The launcher that installs and runs the pinned lint toolchain |
| `.github/workflows/ci.yml` | Tests, lint, docs and vulnerability checks |
| `.github/workflows/release-please.yml` | Release PRs, tags and GitHub releases |
| `.github/dependabot.yml` | Weekly updates of the modules' dependencies and the actions |
| `release-please-config.json`, `.release-please-manifest.json` | The modules release-please versions, and their released versions |

## License

MIT; each module carries its own `LICENSE`.
