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
| `online` | boolean | `false` when no forge data was used (`--no-network` without a mirror, no usable `origin` remote). With `--no-network` and a synced `git why mirror`, it is `true` and the data comes from the local copy. |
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

## `--pr` output

`git why --pr <n> --json` prints one document per pull request (`schemaVersion` 1):

```json
{
  "schemaVersion": 1,
  "pullRequest": { "number": 123, "title": "Raise the limit", "url": "https://github.com/acme/widgets/pull/123", "merged": false, "baseRev": "<merge base sha>" },
  "regions": [
    { "path": "w.go", "newPath": "w.go", "start": 3, "end": 3, "removed": 1, "added": 1, "analysis": { "...": "a regular document as above" } }
  ],
  "skipped": [{ "path": "go.sum", "reason": "lockfile, generated or vendored file", "lines": 2 }],
  "online": true,
  "notices": []
}
```

Each region is a block of old lines the pull request rewrites or removes, numbered at `baseRev`; `path` is the file at the base and `newPath` its name after the pull request. `analysis` is the full document of the top-level format for that block, or `null` with an `error` message when it could not be traced. `skipped` lists changes that were not explained, with the reason.

## `--diff` output

`git why --diff --json` prints the same document as `--pr`, with a `diff` object in place of `pullRequest`:

```json
{
  "schemaVersion": 1,
  "diff": { "label": "uncommitted changes", "staged": false, "baseRev": "<sha the regions are numbered at>" },
  "regions": [ { "path": "w.go", "newPath": "w.go", "start": 3, "end": 3, "removed": 1, "added": 1, "analysis": { "...": "a regular document" } } ],
  "skipped": [],
  "online": false,
  "notices": []
}
```

`label` says what was compared (`uncommitted changes`, `staged changes`, with ` against <rev>` or ` and commits since <rev>` when `--base` is used). `baseRev` is HEAD, the `--base` revision, or the merge base with it under `--branch`. `online` is true when a forge was reachable to enrich the timelines. When there is nothing to explain, `regions` is empty and `notices` says so.

## `--hotspots` output

`git why --hotspots --json` prints (`schemaVersion` 1):

```json
{
  "schemaVersion": 1,
  "hotspots": [
    { "file": "svc/limits.go", "start": 12, "end": 12, "changes": 5, "text": "maxAttempts := 3", "lastChanged": "2025-03-11", "reviewThreads": 2 }
  ],
  "skipped": []
}
```

With `--by-file` the `hotspots` array is empty and a `files` array ranks files instead:

```json
"files": [
  { "file": "svc/limits.go", "lines": 4, "rewrites": 17, "peak": 6 }
]
```

With `--by-dir N` the `hotspots` array is empty and a `dirs` array ranks directories (cut to N path segments; top-level files are `"."`) by total rewrites, then peak, then name:

```json
"dirs": [
  { "dir": "svc/api", "files": 3, "lines": 9, "rewrites": 31, "peak": 6 }
]
```

With `--by-ext` the `hotspots` array is empty and an `exts` array ranks file extensions (lower-case with the dot, `"(none)"` for files without one) by total rewrites, then peak, then name:

```json
"exts": [
  { "ext": ".go", "files": 12, "lines": 40, "rewrites": 133, "peak": 9 }
]
```

With `--by-commit` the `hotspots` array is empty and a `commits` array ranks the commits that replaced the most existing lines, then by files touched, then by hash. `lines` counts lines written by hunks that replaced old lines (pure additions and deletions do not count; commits outside `--since` or listed in an ignore-revs file are left out):

```json
"commits": [
  { "sha": "9f8e7d6…", "date": "2025-03-11", "subject": "Reformat with gofmt -s", "lines": 412, "files": 37 }
]
```

With `--by-author` the `hotspots` array is empty and an `authors` array ranks authors by the lines their commits wrote in place of existing lines, then by commits, files and name (authors are told apart by email, after `.mailmap`; `email` is omitted when git has none):

```json
"authors": [
  { "name": "Ann Lee", "email": "ann@example.com", "lines": 412, "commits": 9, "files": 31 }
]
```

`lines` counts the meaningful lines rewritten at least `--min-changes` times, `rewrites` sums their revision counts minus one, and `peak` is the highest revision count. Files are sorted by `rewrites`, then `peak`.

`changes` is the number of commits on the first-parent history that rewrote the lines `start` to `end` (1-based, as of HEAD); adjacent lines with the same count form one entry. `lastChanged` is the UTC date of the newest commit that rewrote any line of the entry (omitted when unknown). Blank lines and lines without letters or digits are never listed. `skipped` names files whose replayed line count disagreed with HEAD and were left out. `reviewThreads` is present only when an offline mirror (`git why mirror sync`) holds review threads anchored on those lines. Hotspots are sorted by `changes`, then by `reviewThreads`, then by run length.
