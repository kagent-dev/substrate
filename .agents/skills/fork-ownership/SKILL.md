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
