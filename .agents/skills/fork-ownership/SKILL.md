---
name: fork-ownership
description: Mark kagent-dev/substrate fork changes to files shared with agent-substrate/substrate and test them in kagente2e. Use when editing an upstream file in this fork, resolving upstream sync conflicts, testing fork-only behavior, or reviewing where fork-only code belongs.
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

## Testing fork behavior

The markers show which lines are the fork's, not that those lines still work.
Each block that changes behavior needs a test in `kagente2e/`. That module sits
outside the shared tree, so a sync cannot drop or rewrite it the way it can a
`_test.go` file next to the block. Tests beside the code are fine as well, but
they don't count toward this requirement.

- **Choose the tier.** Put a block in an importable package (`internal/`,
  `pkg/`) under a `kagente2e/contract` test, which needs no cluster. Put a
  block in a `main` package, in flag or startup wiring, or in manifests and
  charts under a `kagente2e` E2E suite that runs in `kagent-helm-e2e`.
- **Name the block.** Write the scenario as Given / When / Then in the test's
  doc comment and say which file's Kagent block it covers. A failure after a
  sync should point at the block to re-apply.
- **Prove the test fails without the block.** Revert the block to upstream's
  behavior, or change the one line that carries the fork's behavior (for
  example `P384` to `P256`). Run the test and confirm it fails. Then restore
  the file with `git checkout -- <path>`. A test that still passes with the
  block reverted is checking something else. Record each revert and the
  failing test in the PR body. Don't commit a revert.
- **Assert only what the fork changes.** Upstream can rename, add or reorder
  anything outside the block, so a test that pins it fails on a sync that kept
  every block intact. Find what you check by the property the fork sets, not
  by upstream names: scan `manifests/` for every `ECC_CURVE` rather than one
  Deployment's container, and select a key by its ID rather than by position.
  Then require at least one match, so a deleted block still fails. Avoid exact
  counts, error text, exit codes, file lists and call structure that upstream
  owns, and leave upstream-owned settings that sit near the block (such as an
  encoding or a sibling socket) unchecked. If you keep an upstream behavior as
  a control, label it as one in the test and the README.
- **Map it.** Add a row to the scenario table in `kagente2e/README.md`. If no
  test can isolate a block, for example because an E2E test can't tell its
  behavior apart from upstream's, list it under Gaps with the reason. An
  undocumented gap reads as covered.

During a sync, run `go -C kagente2e test -count=1 ./...` after the merge
and before committing. `-count=1` matters: Go's test cache does not track the
manifests and source files outside the module that the tests read. `kagent-helm-e2e` runs the E2E suites on the sync PR. A failure in
either means a block survived the merge but stopped working: fix the block,
not the test. The exception is a test that pinned an upstream detail; make it
assert only the fork's change instead.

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
