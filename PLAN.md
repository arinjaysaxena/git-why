# git-why plan

Status: v1.0.0 released; working on roadmap. Spec: [docs/DESIGN.md](docs/DESIGN.md).

v0.1 was a Node prototype. v1 is a rewrite in Go as a single static binary, with a line-range history walker, a GitHub forge using GraphQL review threads, an evidence graph with relevance ranking, citation-checked narration and goreleaser packaging.

Rules for v1:
- Work through the milestones in order; one or two tasks per working session, each a complete, tested change.
- v1 ships only when **every acceptance criterion** below passes and not before 2026-12-04.
- After v1 ships, keep going down the Roadmap section. There is always a next task.

## Milestone 1: Go foundation (2026-11-27)
- [x] Go module, `cmd/git-why` with cobra, Makefile, golangci-lint, CI (`go test -race`) on Linux, macOS, Windows
- [x] `internal/testrepo`: build temp git repos with scripted histories (commits, renames, moves, merges, squash merges)
- [x] `internal/target`: parse `file:line`, `file:a-b`, `file#Symbol`, `--fn`

## Milestone 2: git layer + history (2026-11-28)
- [x] `internal/gitx`: blame porcelain, `log -L` with sentinel format, show, remote parsing (https/ssh, GitHub Enterprise hosts)
- [x] `internal/history`: walk a line range back through commits, follow renames and moves, depth and since limits
- [x] Per-commit hunk restricted to the target range

## Milestone 3: symbol locator (2026-11-29)
- [x] `go/parser`-based locator for Go functions, methods and types
- [x] Brace/indent scanner for TS/JS, Java, Python and Rust with fixture files
- [x] Wire `--fn` and `#Symbol` into history

## Milestone 4: GitHub forge (2026-11-30)
- [x] REST: commit → PRs; issues; token discovery (`GITHUB_TOKEN`, `GH_TOKEN`, `gh auth token`)
- [x] GraphQL: PR body, closing issues, review threads with path/line/originalLine; filter to the target range
- [x] Rate-limit-aware limiter, bounded worker pool, graceful degradation; httptest fixtures

## Milestone 5: cache + evidence (2026-12-01)
- [x] On-disk cache with ETag revalidation; `git why cache clear|stats`
- [x] Evidence graph types and builder; reference parsing (`#123`, `GH-123`, URLs)
- [x] Relevance ranking and pruning; `--explain`

## Milestone 6: output + narration (2026-12-02)
- [x] `--raw` terminal timeline and `--json` (schemaVersion 1, `docs/json.md`); golden tests
- [x] OpenAI-compatible streaming client (Ollama default), prompt with evidence IDs
- [x] Citation checker that drops or flags uncited sentences; no-model fallback to `--raw`

## Milestone 7: parity + packaging (2026-12-03)
- [x] Feature parity with the Node prototype; delete the Node code (repo is Go only)
- [x] goreleaser config (linux/darwin/windows, amd64/arm64, checksums, Homebrew formula); snapshot build in CI
- [x] Opt-in e2e (`make e2e`) against public repositories

## Milestone 8: v1 release (2026-12-04)
- [x] README rewrite: pitch, real example, install (`go install`, Homebrew, binaries), CLI reference, configuration, how it works
- [x] CHANGELOG, tag v1.0.0, release notes

### v1 acceptance criteria
- [x] No JavaScript left in the repo; `go vet` and golangci-lint clean
- [x] History walker passes fixture tests for renames, moves, merges and squash merges
- [x] Review threads are correctly filtered to the target lines (fixture with drifted `originalLine`)
- [x] Narration never outputs an uncited sentence (tested with a fake model)
- [x] Works with no token and with `--no-network`, with clear notices
- [x] goreleaser snapshot builds all targets in CI
- [x] CI green on Linux, macOS and Windows

## Roadmap (after v1, keep working down this list)
- [x] GitLab forge client (merge requests, discussions, closing issues) behind the Forge interface
- [x] GitLab wiring: remote host detection, `GITLAB_TOKEN`, `GIT_WHY_FORGE` override
- [x] `git why --pr <n>`: explain every non-trivial change in a PR from its history
- [x] Editor integration: `git why lsp`, a stdio language server that answers hover requests with the `--hover` card (one Go binary for every editor, no JavaScript in the repo; replaces the VS Code extension idea)
- [x] Interactive TUI (bubbletea) to browse the evidence graph (`--tui`)
- [x] Batch mode: `git why --hotspots` lists the most-rewritten lines in a repo (local history)
- [x] Offline issue mirror: `git why mirror sync` stores PRs, review threads and issues once; `--no-network` then answers from it
- [x] Benchmarks for the hotspot replay and history walk (`make bench`); the replay now edits equal-size hunks in place
- [x] Benchmarks on large histories and history-walk caching (entries keyed by starting commit; `BenchmarkWalkLargeHistory`)
- [x] Hotspots weighted by review threads from the offline mirror (`reviewThreads`, tie-break after `changes`)
- [x] `--hotspots --by-file` ranks files by total rewrites; `--min-changes N` raises the revision threshold
- [x] Hotspots show when each run was last rewritten (`lastChanged`; replay tracks per-line commit times)
- [x] `--hover`: compact markdown card (origin, last change, closing issues, top review remarks) that editor integrations can show without parsing `--json`
- [x] `--since` accepts relative ages (`90d`, `6w`, `3m`, `2y`) as well as dates
- [x] `--hotspots --exclude PATTERN`: leave vendored and generated files out of the scan (git pathspecs, repeatable)
- [x] `--hotspots --markdown`: paste-ready tables for lines and for `--by-file`
- [x] `git why --diff`: explain uncommitted, staged or branch changes from the history of the lines they replace (`--staged`, `--base`, `--branch`); works offline
- [x] Honour `blame.ignoreRevsFile` / `.git-blame-ignore-revs` (`--ignore-revs-file`, `--no-ignore-revs`) so bulk reformatting commits drop out of a line's history
- [x] `--hotspots` honours the ignore-revs list: listed commits move lines but add no rewrite and are never a line's last change
- [x] `--hotspots --sort recent`: list line runs by when they were last rewritten instead of by rewrite count
- [x] `--hotspots --by-dir N`: rank directories (cut to N path segments) by total rewrites, in text, `--markdown` and `--json` (`dirs`)
- [x] `--hotspots --fail-above N`: print the report, then exit 1 when any line was rewritten more than N times (CI gate)
- [x] `--hotspots --csv`: the line, file (`--by-file`) and directory (`--by-dir`) rankings as CSV for spreadsheets and scripts, with formula-neutralised cells
- [x] `--hotspots --by-ext`: rank file extensions by total rewrites, in text, `--markdown`, `--csv` and `--json` (`exts`)
- [x] `--hotspots --fail-file-above N`: CI gate on a file's total rewrites, alongside the per-line `--fail-above`
- [x] `--hotspots --by-commit`: rank the commits that rewrote the most existing lines, in text, `--markdown`, `--csv` and `--json` (`commits`)
- [x] `--hotspots --by-commit --ignore-revs`: print the biggest rewriting commits in ignore-revs file format (`--min-lines N`), ready to append to `.git-blame-ignore-revs`
- [x] `--hotspots --by-author`: rank authors (by email, after `.mailmap`) by the existing lines their commits rewrote, in text, `--markdown`, `--csv` and `--json` (`authors`)
- [x] `--hotspots --fail-commit-above N`: CI gate that exits 1 when one commit rewrote more than N existing lines, naming the commit
