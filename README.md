# project-standards

The standards every project follows regardless of language, and the automation
that keeps projects in line with them. The design is in [`docs/adr/`](docs/adr/)
and the vocabulary in [`CONTEXT.md`](CONTEXT.md).

## What a project gets

- **Shared checks:** formatting, build, vet, lint and known vulnerabilities
  (Go), formatting of the other files except Markdown (oxfmt, ADR 0013),
  Markdown, spelling, secrets, third-party trackers (the cookie and privacy
  standard), crawler policies and commit messages. Every tool is pinned in
  [`ci/tools.go`](ci/tools.go). oxfmt is not a Go program: the first run
  downloads its pinned release, verifies the SHA-256 and caches it in the
  user cache directory. A Node or Deno project formats with its own tool,
  so oxfmt does not run there.
- **Generated tool configs:** `.golangci.yaml`, `.markdownlint-cli2.yaml`,
  `.gitleaks.toml`, `.commitlint.yaml` and, outside Node and Deno projects,
  `.oxfmtrc.jsonc`, written from the base configs in
  [`templates/base/`](templates/base/) merged with the project's overrides,
  for a Node project a `pnpm-workspace.yaml` (ADR 0008),
  and for a Go project of kind cli a `.goreleaser.yaml` that builds its
  `name` from its `entrypoint`'s directory, or `cmd/<name>`. A project that
  sets `tools.lefthook` also gets a `lefthook-local.yaml`, the one layer that
  can override a shared hook. Don't edit them; edit `mklv.config.json`.
- **One CI/CD workflow:** [`cicd.yaml`](.github/workflows/cicd.yaml) checks,
  releases and deploys every project, chosen by its languages and `kind`.
- **Hooks:** the base [`lefthook.jsonc`](lefthook.jsonc) runs the full check on
  every commit and lints the commit message. The lint rejects agent
  attribution, such as a `Co-authored-by` trailer for Claude or Copilot. The
  fix command (`mage ci:fix` or `project-standards fix`) installs the hooks,
  and the check command fails outside CI when they are missing or lefthook is
  not on PATH.
- **Conformance:** a weekly workflow keeps the standard files current in every
  project with the `mklv-conform` topic.

## Written standards

Some standards are rules for the code and the sites, not files or checks.
Reviews check changes against them.

| Standard | Covers | ADR |
| --- | --- | --- |
| [Cookies and privacy](docs/standards/cookies-and-privacy.md) | Cookies, third-party resources, analytics, the privacy section, accounts | 0012 |

The `trackers` check enforces part of the cookie and privacy standard. It
fails if a page source names a known tracker host. A project that serves no
web page sets `"tools": {"trackers": {"skip": true}}` in `mklv.config.json`.

The `robots` check fails if a crawler policy lets crawlers fetch the URLs with
a query. A search or a filter page answers each query, so a crawler that
follows them makes thousands of requests. A Go site serves the shared policy
of mklv-ui `robots` and adds its own lines with `robots.Extra`. The check
fails on Go code that writes a policy of its own. A `robots.txt` file must
block the queries in its `User-agent: *` group with `Disallow: /*?`, or
`Disallow: /` for an app.

## Using it

### Go projects

Import the `ci` package from the project's magefiles:

```go
//go:build mage

package main

import (
 //mage:import ci
 "github.com/dmikalova/project-standards/ci"
)

func init() {
 // Optional: extra build steps and 100% coverage areas.
 ci.ExtraBuilds = nil
 ci.CoverGates = nil
}
```

Validate locally with `mage ci:fix && mage ci:check`.

### Lighthouse scores

A site imports the `pagespeed` package to score its pages with the same test
that pagespeed.web.dev runs:

```go
import (
 //mage:import pagespeed
 _ "github.com/dmikalova/project-standards/pagespeed"
)
```

Run `mage pagespeed:check learn.keyforge.cards`. The target runs the mobile
and desktop profiles and prints the performance, accessibility, best practices
and SEO scores, then the audits that lose points. It saves each full
Lighthouse result as JSON in `$TMPDIR/pagespeed/`. The API key comes from
`$PAGESPEED_API_KEY`, or from the `pagespeed` secret in Secret Manager through
`gcloud`. The infrastructure stack `gcp/infra/baseline` makes the key.

`mage pagespeed:pages <file>` scores each page of a page list. Each page is
expected to pass every audit: a performance audit at 90 or more, any other
audit at 100. A failing audit fails the run, unless an ignore line of the list
matches it, such as
`ignore is-crawlable https://gallery.keyforge.cards/?q=* # search pages are noindex`.
The package documentation has the full rules.

To score the pages each week and post a summary to Discord #maintenance, call
the `pagespeed.yaml` workflow. It runs `mage pagespeed` by default:

```yaml
on:
  schedule:
    - cron: "0 10 * * 1"
  workflow_dispatch:
jobs:
  pagespeed:
    uses: dmikalova/project-standards/.github/workflows/pagespeed.yaml@main
    permissions:
      contents: read
      id-token: write
```

### Database schema

A `cloudrun` project with a `db/schema.hcl` gets its schema applied by the
cicd workflow before the deploy. The workflow plans the change with
`atlas schema diff`. Then `project-standards db-guard` checks the plan. The
guard refuses a plan that:

- drops a table, a schema or a column
- drops a constraint or an index and does not add it again with the same name
- drops a constraint or an index with `CASCADE`

A drop and an add of the same name is a replacement, such as a new limit in a
CHECK constraint. The workflow applies it. The guard does not find a column
type change, so review a plan that makes a column type narrower.

Import the `db` package to plan and apply the schema locally:

```go
import (
 //mage:import db
 _ "github.com/dmikalova/project-standards/db"
)
```

- `mage db:diff` prints the plan against the app database and the
  destructive changes in it.
- `mage db:apply` prints the plan and asks for the schema name. Then it
  applies the plan. It stops if the plan changes after it shows it. Use it
  for a plan that the workflow refuses, then run the workflow again.
- `mage db:guard <file>` checks a plan file.

The targets find the database the same way as the workflow. The app name is
the `name` in `mklv.config.json`, or the repository name. The schema is the
app name with underscores for dashes. The database URL is
`$DATABASE_URL_SESSION`, or `DATABASE_URL_SESSION` in the `<name>-config`
secret in `mklv-infrastructure`, read with `gcloud`. The targets do not print
the URL. Atlas plans in a Docker container, so Docker must run.

### Test database

The `testdb` package starts a throwaway Postgres for the tests and the UI
checks of an app with a `db/schema.hcl`. Each start makes a new container on
a free local port, with a random password, and applies the schema with Atlas.
Stop removes the container. No test database is kept or shared.

- In a store test package, call `testdb.Main` from `TestMain`. It sets the
  URL variable of the tests. If the variable is already set, it uses that
  database.
- In a magefile, call `testdb.Start` and `Stop` around the UI check.

Docker must run. Without Docker the database tests skip, except in CI. Atlas
is the `atlas` binary on the PATH, or else the `arigaio/atlas` image.

### Live reload

The `dev` package runs a site for local work, for a `mage dev` target. It
builds the site, runs it behind a proxy at <http://localhost:8080>, and
watches `internal/` and `cmd/`. After a change it builds and starts the site
again and reloads each open page. A failed build prints its error and keeps
the last good server. Set `DEV_PORT` to use another port.

### Other projects

Install the binary (dotfiles does this):

```bash
GOBIN=~/.local/bin go install github.com/dmikalova/project-standards/cmd/project-standards@latest
```

Validate locally with `project-standards fix && project-standards check`.

### OpenTofu projects

The pre-commit hook runs `project-standards tofu-validate`. It runs
`tofu validate` in every Terramate stack and needs no access to the secrets.

1. It copies the project to a mirror in the git directory.
2. It replaces each `*.sops.json` file with a stand-in. The stand-in has the
   same keys and dummy values, and its age key exists only for that run.
3. It runs `tofu init -backend=false` in a stack only if validation fails
   without it. The first run downloads the providers, so it is slow.

The check finds a wrong reference, type or secret name. It does not find a
secret value with a wrong format. The deploy job validates with the real
values.

If a key ends in `_base64`, its dummy value is base64. If a key ends in
`_token`, its dummy value has 40 characters.

### Every project

- `lefthook.jsonc` includes the base config:

  ```jsonc
  {
    "remotes": [
      {
        "configs": ["lefthook.jsonc"],
        "git_url": "https://github.com/dmikalova/project-standards",
        "ref": "main",
        "refetch": true
      }
    ]
  }
  ```

  Run `mage ci:fix` (Go) or `project-standards fix` after cloning. It installs
  the hooks. The check command fails until they are installed.

- `paseo.json` sets the [Paseo](https://paseo.sh) worktree setup. Each new
  worktree is trusted for Claude Code (`paseo-trust`, in the den Paseo image)
  and gets the lefthook hooks. A step is skipped if its tool is not installed.
- `.github/workflows/cicd.yaml` calls
  `dmikalova/project-standards/.github/workflows/cicd.yaml@main`.
- `mklv.config.json` is optional. It declares the `kind` (cli, cloudrun, image,
  library or infra), deploy settings, tool overrides and ignore-file additions; see
  [`schema/mklv.config.schema.json`](schema/mklv.config.schema.json).

`project-standards conform` writes all of these from the templates, and the
weekly conformance workflow runs it for opted-in projects.
