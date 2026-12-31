---
name: fork-ownership
description: Mark kagent-dev/substrate fork changes to files shared with agent-substrate/substrate. Use when editing an upstream file in this fork, resolving upstream sync conflicts, or reviewing where fork-only code belongs.
---

# Mark Fork Changes

Every change this fork makes to a file it shares with upstream sits inside a
marker block, written in the file's comment syntax:

```go
// --- Start Kagent ---
fork-only lines
// --- End Kagent ---
```

Removing every `Kagent` block from a shared file must leave upstream's version
of it, except that upstream lines may be missing where a block now stands: the
block replaced them. Merge conflicts and review then show at a glance which
lines the fork owns.

## Where markers go

- **New files** that upstream does not have belong to the fork and need no
  markers. Prefer a new file over a large block in a shared one.
- **Replacements** put the fork's version of the lines in the block, without the
  upstream lines it replaces.
- **Deletions** get a block that holds only a comment saying what upstream had
  there and why the fork drops it. An empty block tells a reader nothing.
- **Blocks do not nest**, and every start has an end in the same file.
- **Comment syntax** follows the file: `//` for Go, proto, JS and TS; `#` for
  YAML, shell, Python, TOML, Dockerfiles and Makefiles; `--` for SQL.
- **Markers must be comments to the language that reads them.** Put the block
  around the whole YAML key, not inside a folded (`>`) or plain multi-line
  value, where it would become part of the string. Inside a literal (`|`)
  value, a Go raw string or a shell here-document, a marker is fine only in
  the embedded language's own comment syntax, such as `#` in an embedded YAML
  manifest or `//` in a generated `go.mod`.
- **Indentation** of the two markers may differ. gofmt indents a comment to the
  code that follows it, so a block that replaces an `if` line ends inside the
  `if` body. Extending the block to the closing brace would claim upstream lines.
- **Go formatting:** a comment line ends a gofmt alignment run, so marking a
  struct field or composite-literal key realigns its upstream neighbors. Leave
  them outside the block: spacing between Go tokens is gofmt's, not the fork's,
  and a block around them would make a sync keep the fork's copy of upstream
  lines.

## Unmarked files

Markdown is edited without markers, since they would render in user docs.
`vendor/`, `go.mod`, `go.sum` and generated golden JSON are generated or have
no comment syntax. Merged PostgreSQL migrations are locked by
`hack/verify/postgresql-migrations.sh`, so they cannot hold markers.
Manifests that `hack/render-manifests.sh` renders from the fork's charts are
generated: change the chart instead.

## Checking

`internal/forkmarkers` enforces the convention in `go test ./...`, so every PR
runs it. `TestRepository` compares the checkout with the upstream commit in
`hack/fork/upstream-base` and needs that commit in the clone (`fetch-depth: 0`
in CI). Run the same check directly, with every finding and its fix:

```sh
go run ./internal/forkmarkers/cmd/forkmarkers check
```

To mark an unmarked change, edit the file and run
`go run ./internal/forkmarkers/cmd/forkmarkers wrap <path>`. It wraps each
difference from upstream in a block and adds empty blocks for deletions, which
it lists: write the comment each one needs. Review the placement, run `gofmt`,
and check again.

`hack/fork/ownership.yaml` holds what markers cannot express, each entry with a
reason:

- `exempt`: shared paths that are not checked, such as generated files.
- `removed`: upstream files the fork deletes.
- `embedded`: files whose markers sit inside a literal, YAML value or shell
  here-document whose language reads them as comments, such as a
  `postgresql.conf` value.
- `backports`: upstream commits applied before a sync. Each entry fails once
  `hack/fork/upstream-base` contains its commit, prompting its removal. On a
  release branch, name the commit from the upstream release branch, because a
  cherry-pick has a new SHA.

The check also fails on a block with nothing inside it, so every deletion
explains itself. In Go files it compares lines with the spacing between tokens
collapsed, so gofmt realignment caused by a marker is not a fork change; spacing
inside strings and comments still counts.

Entries whose patterns match no file fail the check, so the manifest stays
current. Change `internal/forkmarkers` and the manifest in ordinary fork PRs,
not in sync merges.

Parity alone cannot judge a sync: a conflict resolved with upstream's side
drops a block and still matches upstream, and one resolved with the fork's side
can lose an upstream line that a block now stands in place of. During a sync
merge, or with `-base <fork commit>` afterwards, run:

```sh
go run ./internal/forkmarkers/cmd/forkmarkers sync
```

It also checks that `hack/fork/upstream-base` moved forward to the merged
commit, matches each block with the fork tip, and fails on dropped or
duplicated blocks, blocks that lost lines with nothing in their place, deleted
fork-only files (those upstream did not have at the old pin), lost upstream
changes, and changes to `internal/forkmarkers` or `hack/fork` beyond the pin and
removed manifest entries. A `Drop-Fork-Block: <path>#<n>` trailer on the merge
commit acknowledges a block dropped or trimmed on purpose, and
`Drop-Fork-Block: <path>` a fork-only file. Moved, modified, absorbed and added
blocks, moved fork-only files, and deleted fork-only files under an exempt path
are listed for review, not failed. The `fork-sync` workflow runs it on every PR labeled
`upstream-sync` or that changes the pin, using the checker built from the PR's
base so the sync cannot change its judge. A labeled PR that leaves the pin
unchanged fails.
