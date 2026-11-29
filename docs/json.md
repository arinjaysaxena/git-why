# `--json` output (schemaVersion 1)

`git why <target> --json` prints one JSON document on stdout. Notices (missing token, rate limits, skipped lookups) go to stderr and are also listed in the document. The document is stable within a `schemaVersion`: fields are only ever added, never renamed or removed. A breaking change bumps the version.

```json
{
  "schemaVersion": 1,
  "target": { "file": "internal/retry/backoff.go", "start": 4, "end": 4, "rev": "HEAD", "code": ["\tmaxAttempts := 3"] },
  "stop": "introduced",
  "online": true,
  "notices": [],
  "graph": { "nodes": [], "edges": [], "unresolved": [] }
}
```

## Top level

| Field | Type | Meaning |
|---|---|---|
| `schemaVersion` | number | Always `1` for this document. |
| `target` | object | The lines that were explained, after resolving symbols. |
| `stop` | string | Why the history walk ended: `introduced` (reached the commit that created the lines), `depth` (older history exists; raise `--depth`), `since` (older history excluded by `--since`), `empty` (no commit touched the range). |
| `online` | boolean | `false` when no forge was consulted (`--no-network`, no usable `origin` remote). |
| `notices` | string[] | Degradations such as a rate-limited forge. Never `null`. |
| `graph` | object | The pruned evidence graph. |
| `ranking` | object[] | Present only with `--explain`: every node's score, breakdown and pruning decision, best first. |

### `target`

| Field | Type | Meaning |
|---|---|---|
| `file` | string | Slash-separated path relative to the repository root. |
| `start`, `end` | number | 1-based inclusive line range at `rev`. |
| `symbol` | string | Qualified symbol name the locator matched; omitted for line targets. |
| `rev` | string | Revision that was walked (`HEAD`). |
| `code` | string[] | The target lines at `rev`. |

## `graph`

`nodes` are listed with commits first in history order (newest first), followed by pull requests, issues and review comments in discovery order. Node `id`s (`C1`, `PR1`, `I1`, `R1`) are stable within one document and are what narration cites. Pruned nodes are absent, but ids keep their original numbering, so gaps are normal.

### Node

Fields that do not apply to a kind are omitted.

| Field | Kinds | Meaning |
|---|---|---|
| `id` | all | `C<n>`, `PR<n>`, `I<n>` or `R<n>`. |
| `kind` | all | `commit`, `pr`, `issue` or `review_comment`. |
| `title`, `body`, `author`, `url` | all | Text as written. `author` is the commit author name for commits and the login otherwise. |
| `time` | all | RFC 3339 UTC: authored time (commits), merge time (PRs), comment time (review comments). |
| `sha` | commit | Full commit hash. |
| `number` | pr, issue | PR or issue number. |
| `merged` | pr | Whether the pull request was merged. |
| `state`, `labels` | issue | `open` or `closed`, and the label names. |
| `path`, `line`, `resolved`, `outdated` | review_comment | Where the thread is anchored (`line` falls back to the original line when the thread is outdated) and its state. |
| `introduced` | commit | This commit created the traced lines. |
| `renamed` | commit | This commit moved the file. |
| `added`, `removed` | commit | Lines of the target range the commit added or removed. |
| `lineOverlap` | commit | Fraction (0-1) of the target range the commit's hunks cover. |
| `maintainer` | all | The author is known to have write access. |

### Edges

`{ "from": "C1", "to": "PR1", "type": "introduced-by" }`

| Type | Direction |
|---|---|
| `introduced-by` | commit → the pull request that brought it in |
| `discussed-in` | review comment → its pull request |
| `closes` | pull request or commit → an issue it closes |
| `mentions` | any node → an issue or pull request its text refers to |

### `unresolved`

References found in the text that were not fetched (other repositories, failed or skipped lookups): `{ "number": 12, "owner": "acme", "repo": "other", "kind": "issue", "closes": true, "raw": "acme/other#12" }`. `owner`, `repo`, `kind` and `closes` are omitted when empty or false.

## `ranking` (with `--explain`)

```json
{ "id": "C1", "total": 4.2, "parts": [{ "name": "overlap", "value": 3, "note": "covers the whole range" }], "kept": true }
```

Pruned nodes have `"kept": false` and a `reason`.
