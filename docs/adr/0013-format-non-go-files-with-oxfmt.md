# 13. Format non-Go files with oxfmt

Status: accepted.

This decision records the tool that formats the files that are not Go or
Markdown, and how the gate gets that tool.

## Context

The shared checks format Go files only. The other files in a project, such
as JavaScript, CSS, JSON, YAML and HTML, had no shared formatter. Deno
projects used `deno fmt`, but Deno is being retired.

The user wants one fast formatter that covers many file types and needs no
Node.

The options:

| Option | File types without a plugin | Runtime | Notes |
| --- | --- | --- | --- |
| oxfmt | JS, TS, JSON, CSS, YAML, TOML, Markdown, HTML | One binary | 0.x. Output changes between releases. |
| Biome | JS, TS, JSON, CSS, YAML, Markdown | One binary | No TOML. The HTML formatter is experimental. |
| dprint | JSON, TOML, Markdown | One binary and Wasm plugins | Each other language is a plugin with its own pin. |
| Prettier | JS, TS, JSON, CSS, YAML, Markdown, HTML | Node | TOML needs a plugin. Slowest of the four. |

None of the options is a Go program, so `go run` cannot run it. ADR 0004
pins every shared tool as a `go run` package.

## Decision

**oxfmt formats the files that are not Go or Markdown. The gate runs the
standalone oxfmt binary from the oxc releases, pinned to one version, with
the SHA-256 of each platform's archive.**

- `ci/tools.go` pins the release and the SHA-256 of each archive. The
  release has no checksum file. The sums come from the `digest` field of
  each asset in the GitHub releases API.
- `checks.DownloadRun` downloads the archive for the platform, verifies the
  SHA-256, and caches the tool in the user cache directory. Later runs use
  the cache. An unsupported platform or a bad checksum fails the run.
- The fix command runs `oxfmt .` and the check runs `oxfmt --check .`. Both
  exclude Markdown and the generated configs.
- goldmark-lint still owns Markdown. Another decision can move Markdown to
  oxfmt.
- Each project gets a generated `.oxfmtrc.jsonc`. Its base ignores test
  fixtures (`**/testdata/**`) and minified files. A project adds its own
  settings under `tools.oxfmt` in `mklv.config.json`.
- A Node project formats with Vite+ (ADR 0008), and a Deno project formats
  with `deno fmt`. The shared formatter does not run in these projects, and
  they get no `.oxfmtrc.jsonc`.

This decision amends ADR 0004: oxfmt is the one shared tool that is not a
`go run` package.

## Consequences

- One formatter covers the most file types, with no Node and no plugins.
- oxfmt is 0.x and changes its output often. The pin stops a release from
  changing the gate without notice. A bump can reformat files in every
  project, so bump the pin deliberately and run the fix command in each
  project.
- The first run on a machine needs network access to GitHub.
- Only darwin and linux, on amd64 and arm64, have a pin. Other platforms
  fail the check with a clear error.
- A file that another tool writes must pass the formatter, or the project
  must ignore it under `tools.oxfmt.ignorePatterns`.
