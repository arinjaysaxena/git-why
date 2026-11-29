# git-why

Ask "why is this code like this?" and get a short decision history: what the code was meant to do, what was tried, and which constraints still apply.

Give it `file:line` or a function name. It walks `git blame` to the commit, then (for GitHub remotes) the pull request, linked issues and review comments, and asks a model to write the history. Any OpenAI-compatible endpoint works; local Ollama is the default. An offline `--raw` mode prints the collected evidence with no network and no model.

_Demo GIF: coming soon (recording steps below)._

<!-- To record docs/demo.gif:
  1. In a repo with a GitHub remote and some history, run: git why src/app.go:42
  2. Record with: asciinema rec demo.cast && agg demo.cast docs/demo.gif
  3. Keep it under 20 seconds, add docs/demo.gif and link it here. -->

## Install

Requires git. Build from source with Go 1.23 or newer:

```sh
go install github.com/arinjaysaxena/git-why/cmd/git-why@latest
```

The binary is named `git-why`, so `git why ...` works as a git subcommand once it is on your `PATH`.

## Usage

```sh
git why internal/queue/queue.go:42           # why is this line like this?
git why internal/queue/queue.go:40-60        # a range
git why internal/queue/queue.go --fn retry   # a function, method or type
git why internal/queue/queue.go#retry        # same, symbol syntax
git why internal/queue/queue.go:42 --raw     # evidence timeline only: no model
git why internal/queue/queue.go:42 --json    # machine-readable evidence graph
git why cache stats | clear                  # manage the on-disk cache
```

Flags: `--depth N` (commits to walk, default 8), `--since DATE`, `--no-network`, `--no-cache`, `--explain`, `--model NAME`, `--base-url URL`.

Symbols are located with `go/parser` for Go files and a portable scanner for TS/JS, Java, Python and Rust. If a name is defined more than once, use `file:line`.

### Configuration

| Variable | Purpose | Default |
| --- | --- | --- |
| `GIT_WHY_BASE_URL` | OpenAI-compatible base URL (or `--base-url`) | `http://localhost:11434/v1` |
| `GIT_WHY_MODEL` | Model name (or `--model`) | `llama3.1` |
| `GIT_WHY_API_KEY` | Key sent as a bearer token | unset |
| `GITHUB_TOKEN`, `GH_TOKEN` | Raises the GitHub rate limit; needed for review threads and private repos (falls back to `gh auth token`) | unset |
| `GIT_WHY_CACHE` | Where GitHub lookups are cached | user cache directory |

If GitHub is unreachable, rate limited or rejects the token, git-why prints a notice and continues with local git history only. Every sentence of a model write-up must cite evidence; uncited sentences are dropped.

## How it works

1. **Blame.** `git blame --porcelain` maps the line (or function range) to commits; `git log -L` follows the lines back through earlier commits.
2. **Provider.** For each commit, the GitHub REST API gives the pull requests that introduced it, their descriptions, issues they close or mention, and review comments and discussion (bots and empty approvals dropped, long bodies truncated).
3. **Cache.** Results are stored on disk keyed by repository and commit sha, so repeat runs are free.
4. **Evidence.** Everything is assembled into one evidence document. `--raw` prints it as is.
5. **Write-up.** Otherwise the evidence goes to the model with a prompt that asks for why the code looks like this, what was tried, and which constraints still apply, citing PR and issue numbers.

## Development

```sh
make          # vet, lint, test (-race) and build
```

## License

MIT
