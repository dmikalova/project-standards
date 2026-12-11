# Atlas Schema Workflow

## Requirements

### Requirement: Schema defined in HCL

The app SHALL define its database schema in a declarative HCL file.

#### Scenario: Schema file location

- **WHEN** an app has database tables
- **THEN** the schema is defined in `db/schema.hcl` at the repo root

#### Scenario: Schema scoped to app

- **WHEN** defining the schema
- **THEN** the schema SHALL only define tables in the app's dedicated PostgreSQL
  schema (e.g., `login`, `email_unsubscribe`)

### Requirement: Atlas runnable locally

Developers SHALL be able to run Atlas commands locally for schema operations.

#### Scenario: Local schema apply

- **WHEN** a developer runs `atlas schema apply` locally with DATABASE_URL set
- **THEN** Atlas diffs and applies schema changes to the target database

#### Scenario: Local schema diff

- **WHEN** a developer runs `atlas schema diff` locally
- **THEN** Atlas outputs the planned SQL without applying

#### Scenario: Mage targets for local diff and apply

- **WHEN** an app imports the project-standards `db` package in its magefile
- **THEN** `mage db:diff` prints the plan against the app database
- **AND** `mage db:apply` prints the plan, asks for the schema name, then
  applies it

### Requirement: CI applies schema changes via Atlas

The workflow SHALL use Atlas to diff and apply schema changes during deploy.

#### Scenario: Atlas CLI setup

- **WHEN** the workflow runs
- **THEN** it uses `ariga/setup-atlas@v0` to install the Atlas CLI

#### Scenario: Schema diff against production

- **WHEN** Atlas runs
- **THEN** it compares `db/schema.hcl` against the production database schema

#### Scenario: Schema isolation with --schema flag

- **WHEN** Atlas commands run
- **THEN** they use `--schema <app_schema>` to limit introspection to the app's
  schema

### Requirement: Schema changes applied automatically

The workflow SHALL apply safe schema changes without manual intervention.

#### Scenario: Additive changes auto-applied

- **WHEN** schema changes only add tables, columns, or indexes
- **THEN** Atlas applies them automatically

#### Scenario: Destructive changes blocked by the guard

- **WHEN** schema changes would drop a table, a schema or a column
- **OR** drop a constraint or an index that the plan does not add again with
  the same name
- **THEN** the `project-standards db-guard` step SHALL fail and block the apply

#### Scenario: Replaced constraint or index applied

- **WHEN** schema changes drop a constraint or an index and add it again with
  the same name, such as a new limit in a CHECK constraint
- **THEN** the guard allows the plan and Atlas applies it

#### Scenario: Manual apply for destructive changes

- **WHEN** the guard fails due to destructive changes
- **THEN** the developer SHALL apply manually with `mage db:apply` locally
- **AND** run the workflow again with no schema diff to continue deploy

### Requirement: Schema apply runs before deploy

The workflow SHALL execute schema changes after image push but before Cloud Run
deploy.

#### Scenario: Pipeline order

- **WHEN** the full pipeline runs
- **THEN** the order is: lint → test → build → publish → schema lint → schema
  apply → deploy

#### Scenario: Schema lint failure blocks deploy

- **WHEN** Atlas schema lint detects destructive changes
- **THEN** the deploy step does not run

#### Scenario: Schema apply failure blocks deploy

- **WHEN** Atlas schema apply fails
- **THEN** the deploy step does not run

### Requirement: Schema apply is optional

The workflow SHALL skip Atlas if the app has no schema file.

#### Scenario: No schema file

- **WHEN** `db/schema.hcl` does not exist
- **THEN** the workflow skips the Atlas step

#### Scenario: Schema file exists

- **WHEN** `db/schema.hcl` exists
- **THEN** the workflow runs Atlas schema apply

### Requirement: Database URL fetched from Secret Manager

The workflow SHALL fetch the database connection string from GCP Secret Manager.

#### Scenario: Secret naming convention

- **WHEN** fetching the database URL
- **THEN** the workflow uses secret name `{app-name}-database-url`

#### Scenario: Service account has access

- **WHEN** the workflow fetches the secret
- **THEN** the GitHub Actions deploy service account has
  `secretmanager.secretAccessor` role on the secret
