# git-why

Ask "why is this code like this?" and get a short decision history: what the code was meant to do, what was tried, and which constraints still apply.

Give it `file:line` or a function name. It walks `git blame` to the commit, then (for GitHub remotes) the pull request, linked issues and review comments, and asks a model to write the history. Any OpenAI-compatible endpoint works; local Ollama is the default. An offline `--raw` mode prints the collected evidence with no network and no model.

## What it looks like

Real output (local history only, `--raw`) for `ExecuteC` in [spf13/cobra](https://github.com/spf13/cobra) at v1.8.0:

```text
$ git why command.go --fn ExecuteC --raw --no-network --depth 3

command.go:1052-1137   func (c *Command) ExecuteC() (cmd *Command, err error) {
Decision history (3 commits · 0 PRs · 0 issues · 0 review comments)

2023-09-08  C1   0c72800  "Customizable error message prefix (#2023)"  (@Souma)

2022-10-24  C2   10cf7be  "Check for group presence after full initialization (#1839)"  (@Marc Khouzam)
            Fixes #1831 By moving the check for help group existence to "ExecuteC()" we no
            longer need groups to be added before AddCommand() is called. ...

2022-10-10  C3   8607918  "feat: make InitDefaultCompletionCmd public (#1467)"  (@Gustavo Bazan)

Sources: 0c72800 10cf7be 8607918
Older history exists beyond the walked commits; raise --depth to see it.
Referenced but not fetched: #1467, #1831, #1839, #2023
```

With network access and a token, the `Referenced but not fetched` entries become pull request, issue and review-thread evidence, and a model turns the ranked evidence into three sections (*Why it looks like this*, *Constraints still in force*, *Tried before*) in which every sentence cites an evidence ID.

## Install

Requires git. Pick one:

```sh
# Go 1.23 or newer
go install github.com/arinjaysaxena/git-why/cmd/git-why@latest

# Homebrew (published with each release)
brew install arinjaysaxena/tap/git-why
```

Or download a binary for Linux, macOS or Windows (amd64 and arm64) from the [releases page](https://github.com/arinjaysaxena/git-why/releases) and verify it against `checksums.txt`.

The binary is named `git-why`, so `git why ...` works as a git subcommand once it is on your `PATH`.

## Usage

```sh
git why internal/queue/queue.go:42           # why is this line like this?
git why internal/queue/queue.go:40-60        # a range
git why internal/queue/queue.go --fn retry   # a function, method or type
git why internal/queue/queue.go#retry        # same, symbol syntax
git why internal/queue/queue.go:42 --raw     # evidence timeline only: no model
git why internal/queue/queue.go:42 --json    # machine-readable evidence graph
git why internal/queue/queue.go:42 --tui     # browse the evidence interactively
git why --pr 123                             # explain a pull request from the history of the code it replaced
git why --hotspots [path...]                 # the lines rewritten most often in the repository
git why --diff                               # explain your uncommitted changes from the history of the lines they replace
git why lsp                                  # language server: hover any line to see why it looks that way
git why cache stats | clear                  # manage the on-disk cache
git why mirror sync | stats | clear          # keep a local copy of PRs and issues for offline use
```

`--tui` opens a two-pane browser: the evidence tree (commits, their pull requests, issues and review comments) on the left, the selected item in full on the right. `j`/`k` move, `tab` selects a link from the item (the pull request a commit came from, the issue a PR closes, the review thread), `enter` follows it, `esc` goes back, `pgup`/`pgdn` scroll, `q` quits. It needs an interactive terminal.

Flags: `--markdown` (the evidence timeline as markdown for pull requests and docs, no model), `--hover` (a compact markdown card for editor hovers: where the lines came from, who changed them last, the issues behind them and the top review remarks; no model), `--depth N` (commits to walk, default 8, or 3 when GitHub is queried without a token unless you pass it), `--since DATE|AGE` (a date, or an age such as `90d`, `6w`, `3m`, `2y`), `--ignore-revs-file FILE` / `--no-ignore-revs` (commits listed in `blame.ignoreRevsFile` or `.git-blame-ignore-revs`, the file `git blame` uses, are left out of the history so a mass reformat does not bury the real reasons; a notice says how many were dropped; `--hotspots` honours the same list and does not count those commits as rewrites), `--no-network`, `--no-cache`, `--explain`, `--model NAME`, `--base-url URL`.

`--hotspots` replaces the target with a scan of the whole repository (or of the paths you list). It replays the first-parent history and counts, for every line that exists today, how many commits rewrote it, then lists the runs of lines with the highest counts and the date each run was last rewritten, with `--limit N` (default 20) and `--since DATE` to restrict the window. It uses local history only, so it needs no token or network, and `--json` prints `{schemaVersion, hotspots, skipped}` (see [docs/json.md](docs/json.md#--hotspots-output)). After `git why mirror sync`, each entry also shows how many review threads in the mirrored pull requests are anchored on those lines (`[2 review threads]`; outdated threads are ignored, and line numbers are those of the pull request head, so they can drift for old pull requests), and ties on `changes` are broken by that count. `--min-changes N` raises the revision count a line needs to be listed (default 2), `--exclude PATTERN` (repeatable; a git pathspec such as `vendor`, `'*.lock'` or `docs/generated`) leaves generated and vendored files out of the scan, `--markdown` prints the list (or, with `--by-file`, the file ranking) as a table to paste into an issue or pull request, and `--sort recent` lists the runs by when they were last rewritten (newest first) instead of by rewrite count, and `--by-file` ranks whole files by their total rewrites (`  17  svc/limits.go  4 lines, peak 6×`) to show where churn concentrates before you drill into lines. `--by-dir N` does the same per directory, cut to N path segments (`--by-dir 2` gives `svc/api`; top-level files are grouped as `.`), to find the module that keeps being reworked; the limit applies after grouping, and it combines with `--json` and `--markdown`. `--by-ext` ranks file extensions (`.go`, `.ts`; case-insensitive, files without one are `(none)`) by total rewrites to show which languages churn most. `--by-commit` ranks the commits that replaced the most existing lines (lines written in place of old ones, with the files touched), which finds the bulk reformatting and mass-rename commits worth adding to an ignore-revs file. Add `--ignore-revs` to print them in that file's format (a comment naming each commit, then its hash), `--min-lines N` to keep only commits that rewrote at least N lines, e.g. `git why --hotspots --by-commit --min-lines 200 --ignore-revs >> .git-blame-ignore-revs`. `--by-author` ranks the authors (by email, after `.mailmap`) of those rewriting commits by the existing lines they replaced, with their commits and files, to see who works on code that keeps changing. `--csv` prints the line, `--by-file`, `--by-dir`, `--by-ext`, `--by-commit` or `--by-author` ranking as CSV with a header row (cells that start with `=`, `+`, `-` or `@` get a leading quote so a spreadsheet never evaluates repository text). `--fail-above N` turns the scan into a CI gate: the report is printed as usual and the exit status is 1 when any line was rewritten more than N times, even if `--limit` or `--sort recent` would not list it (the message names the worst line). `--fail-file-above N` is the same gate for whole files: it exits 1 when any file's total rewrites (the `--by-file` figure) exceed N, and names the worst file; `--fail-commit-above N` gates on single commits: it exits 1 when one commit replaced more than N existing lines (the message names it), which catches a bulk reformat that was not added to an ignore-revs file; the three gates can be combined and each reports on its own. Feed a line from the list to `git why <file>:<line>` to see the reasons behind the churn.

`--pr <number>` takes a pull request (GitHub) or merge request (GitLab) instead of a target. It diffs the pull request against its merge base, picks every block of old lines the change rewrites or removes, and prints the decision history of each block as of the base. Pure insertions, new files, binaries, lockfiles, generated or vendored files and whitespace-only edits are listed under "Not explained". The pull request's commits must be in the clone (`git fetch origin pull/123/head`); a squash-merged pull request whose head is missing falls back to its merge commit. It needs the forge, so it cannot be combined with `--no-network`; there is no model write-up for a whole pull request, but `--json` and `--markdown` work (see [docs/json.md](docs/json.md#--pr-output)).

`--diff` does the same for your own work in progress, before there is a pull request: it takes the lines your uncommitted changes (working tree against HEAD) rewrite or remove and prints why each block looks the way it does, so you see the reasons before you overwrite them. `--staged` limits it to the index, `--base <rev>` compares against another revision, and `--base <rev> --branch` measures from the merge base with `<rev>`, so it covers every commit of the current branch plus your working tree (`git why --diff --base origin/main --branch`). It reads local git only, so it needs no token and works with `--no-network`; the forge, when reachable, still enriches the timelines. Untracked files, pure insertions, binaries and generated files are listed under "Not explained". Output formats are the `--pr` ones: text, `--markdown` and `--json` (see [docs/json.md](docs/json.md#--diff-output)).

`git why lsp` is a language server on stdin/stdout that answers `textDocument/hover` with the `--hover` card, so any editor with generic LSP support shows the history of the line under the cursor without a plugin of its own. Register it as a server for the file types you want, for example in Neovim: `vim.lsp.start({ name = 'git-why', cmd = { 'git-why', 'lsp', '--no-network' }, root_dir = vim.fn.getcwd() })`, or in Helix `[language-server.git-why] command = "git-why" args = ["lsp", "--no-network"]` next to your language's own server. It reads the saved file and its git history from disk (not the editor buffer), finds the repository of each file itself, and answers with nothing when the file is untracked or the line is new. `--no-network` keeps hovers fast and offline; `--depth` and `--no-cache` work as for a normal run. Hovers are cancellable and time out after 30 seconds.

Symbols are located with `go/parser` for Go files and a portable scanner for TS/JS, Java, Python and Rust. If a name is defined more than once, use `file:line`.

### Configuration

| Variable | Purpose | Default |
| --- | --- | --- |
| `GIT_WHY_BASE_URL` | OpenAI-compatible base URL (or `--base-url`) | `http://localhost:11434/v1` |
| `GIT_WHY_MODEL` | Model name (or `--model`) | `llama3.1` |
| `GIT_WHY_API_KEY` | Key sent as a bearer token | unset |
| `GITHUB_TOKEN`, `GH_TOKEN` | Raises the GitHub rate limit; needed for review threads and private repos (falls back to `gh auth token`) | unset |
| `GITLAB_TOKEN`, `GL_TOKEN` | Token for GitLab remotes (`PRIVATE-TOKEN` header); needed for private projects and a useful rate limit | unset |
| `GIT_WHY_FORGE` | Force `github` or `gitlab` for hosts that cannot be detected from their name (`gitlab.com` and `gitlab.*` hosts are detected automatically) | auto |
| `GIT_WHY_CACHE` | Where forge lookups and finished history walks are cached | user cache directory |

GitLab (gitlab.com and self-managed) is supported too: merge requests stand in for pull requests, and diff discussions become review threads matched by their original position.

If the forge is unreachable, rate limited or rejects the token, git-why prints a notice and continues with local git history only. Every sentence of a model write-up must cite evidence; uncited sentences are dropped.

## How it works

1. **Walk.** The target is resolved to a line range (symbols are located first). `git log -L` follows that range back through commits, re-anchoring across file renames and moves, and records the hunk each commit applied to those lines. The walk stops at the commit that introduced the lines, at `--depth`, or at `--since`.
2. **Gather.** For a GitHub `origin`, each commit is mapped to its pull requests (squash and rebase merges included). One GraphQL query returns the PR body, closing issues and review threads; threads are kept only when they sit on the target file and overlap the range, allowing for `originalLine` drift. Issues named in commit messages (`#123`, `GH-123`, URLs) are fetched too. Requests run in a bounded pool behind a rate-limit-aware limiter and are cached on disk with ETag revalidation. The finished history walk is cached too, keyed by the commit it starts from, the range and the limits; a commit fixes its whole history, so those entries never go stale (`--no-cache` skips them, `make bench` shows the difference on a 300-commit history).
3. **Rank.** Everything becomes an evidence graph of commits, PRs, issues and review comments. Nodes are scored by how much of the range their hunk touches, recency, review comments on the exact lines, identifiers shared with the code, and maintainer authorship; low scorers are pruned. `--explain` prints the scores.
4. **Narrate.** The ranked evidence, with stable IDs (`C1`, `PR2`, `I1`, `R3`), goes to the model. Every returned sentence must cite an ID that exists; uncited sentences are dropped. If no model answers, or nothing grounded remains, git-why prints the raw timeline instead.

Without a token it still works, with lower rate limits, no review threads and a default walk of 3 commits (pass `--depth` to override); `--no-network` skips GitHub entirely. To keep the pull requests, review threads and issues available offline, run `git why mirror sync` once (it is incremental and resumes after a rate limit; `--limit N` sets how many of the newest commits to cover, `--refresh` refetches); afterwards `--no-network` answers from that copy and says when it was synced. The mirror is stored per repository under the cache directory. Each degradation is reported as a notice on stderr.

## Development

```sh
make          # vet, lint, test (-race) and build
make e2e      # opt-in: real public repositories (needs network; a token for the GitHub cases)
```

Tests build their own git repositories and use `httptest` servers, so the default suite needs no network. See [docs/json.md](docs/json.md) for the `--json` schema.

## License

MIT
