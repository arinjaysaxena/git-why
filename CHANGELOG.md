# Changelog

## 1.0.0 - 2026-12-04

First stable release. git-why is now a single static Go binary that works as the `git why` subcommand.

### History

- Line-range history walker built on `git log -L`: follows lines through renames and moves, handles merges and squash merges, and stops at `--depth` or `--since` (dates or relative ages such as `90d`).
- Targets as `file:line`, `file:a-b`, `file#Symbol` or `--fn`, with symbol locators for Go (`go/parser`), TypeScript/JavaScript, Java, Python and Rust.
- Commits listed in `blame.ignoreRevsFile` or `.git-blame-ignore-revs` drop out of a line's history.

### Evidence

- GitHub forge (REST and GraphQL): commit to PR mapping, closing issues, and review threads filtered to the target lines even when `originalLine` has drifted. GitLab merge requests and discussions behind the same forge interface.
- Rate-limit-aware client with a bounded worker pool, ETag-revalidating on-disk cache (`git why cache clear|stats`), an offline mirror (`git why mirror sync`) and graceful degradation with `--no-network` or without a token.
- Evidence graph with relevance ranking, pruning and `--explain`.

### Output

- `--raw` timeline, `--json` (`schemaVersion: 1`, see `docs/json.md`), `--hover` cards, an interactive `--tui`, and a stdio language server (`git why lsp`).
- Narration through any OpenAI-compatible endpoint (local Ollama by default). Every sentence must cite existing evidence IDs; uncited sentences are dropped or flagged, and with no model reachable the output falls back to `--raw`.
- `--diff` and `--pr` explain local or pull-request changes from the history of the lines they replace; `--hotspots` ranks the most rewritten lines and files.

### Packaging

- goreleaser builds for linux, darwin and windows (amd64 and arm64) with checksums and a Homebrew formula; a snapshot build runs in CI.
- CI runs `go test -race` on Linux, macOS and Windows.
