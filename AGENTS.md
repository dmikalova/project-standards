# project-standards

Conventions specific to this repository, which holds the standards every project
follows and the automation that applies them. See `docs/adr/` for the design and
`CONTEXT.md` for the vocabulary. Written standards, such as
`docs/standards/cookies-and-privacy.md`, are in `docs/standards/`. Check a
change that adds a cookie or a third-party resource against that standard.

## Validating

Run `mage ci:fix && mage ci:check` before calling work done. This repo imports
its own `ci` package, so it checks itself with the same targets it gives every Go
project.

## Tool pins

All tool versions are in `ci/tools.go`. oxfmt is a release binary, not a
`go run` package (ADR 0013). To bump oxfmt:

1. Change the release tag and the version.
2. Get the SHA-256 of each archive from the `digest` field in
   `gh api repos/oxc-project/oxc/releases/tags/<tag>`. The release has no
   checksum file.
3. Run `mage ci:fix` and commit the formatting changes with the bump.

A bump can reformat files in every project. Tell the user before you bump.

## Workflows and actions

| File                         | Purpose                                                    |
| ---------------------------- | ---------------------------------------------------------- |
| `workflows/cicd.yaml`        | The reusable CI/CD workflow every project calls            |
| `workflows/conform.yaml`     | Weekly conformance, and this repo's own action updates     |
| `workflows/self.yaml`        | This repo's own CI/CD, through `cicd.yaml`                 |
| `workflows/pagespeed.yaml`   | Reusable weekly PageSpeed scores, posted to Discord        |
| `actions/detect`             | Detect a project's languages, gate and kind                |
| `actions/check`              | Run a project's checks, shared by cicd and conformance     |
| `actions/setup`              | Build the `project-standards` binary from the same ref     |
| `actions/annotations`        | Collect a run's warnings and notices for Discord           |
| `actions/packages-token`     | Read the GitHub Packages token for a project with .npmrc   |

### Conventions

- Use Workload Identity Federation for GCP auth (no service account keys).
- Hardcode GCP project/region in workflows (convention over configuration).
- Reference this repo's actions by full path at `@main`: inside a reusable
  workflow, `./` resolves against the caller's repository.
- Automation that changes GitHub (branches, commits, repo listing) uses the `gh`
  CLI. Only this repo and infrastructure may use the full-permission GitHub
  token.
- Read the GitHub Packages token with `actions/packages-token`. A project
  with an `.npmrc` needs it. The token is in the Secret Manager secret
  `github-packages-ci`. Only the federated identity of each such project can
  read it. Add a new project to that grant in the infrastructure `platform`
  stack. Do not add the token as a repository secret.
