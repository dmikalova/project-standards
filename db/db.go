// Package db holds the shared mage targets for an app's database schema,
// db/schema.hcl, which the cicd workflow applies with Atlas. A project imports
// it from its magefile:
//
//	//go:build mage
//
//	package main
//
//	import (
//		// mage:import db
//		_ "github.com/dmikalova/project-standards/db"
//	)
//
// which gives:
//
//   - `mage db:guard <file>` checks a planned migration for destructive
//     changes, the check that the cicd workflow runs before it applies a plan.
//   - `mage db:diff` prints the plan against the app's database, and the
//     destructive changes in it.
//   - `mage db:apply` prints the plan, asks for the schema name as
//     confirmation, then applies it. Use it for a plan that CI refuses.
//
// # Destructive changes
//
// The guard refuses a plan that drops a table, a schema or a column, or that
// drops a constraint or an index and does not add it again with the same name.
// A drop and an add of the same name is a replacement, such as a new limit in
// a CHECK constraint, so CI applies it.
//
// # Database
//
// The targets plan the same way as CI: the app name is the name in
// mklv.config.json, else the origin repository name, and the schema is the
// name with dashes as underscores. The database URL is $DATABASE_URL_SESSION,
// else DATABASE_URL_SESSION in the <name>-config secret in
// mklv-infrastructure, read with gcloud. No target prints the URL. Atlas plans
// in a Docker container, so Docker must run.
package db

import (
	"context"
	"fmt"

	"github.com/dmikalova/project-standards/internal/atlas"
	"github.com/dmikalova/project-standards/internal/dbguard"
)

// Guard fails if the planned migration in file has destructive changes.
func Guard(file string) error {
	if err := dbguard.CheckFile(file); err != nil {
		return err
	}
	fmt.Println("db:guard: no destructive changes")
	return nil
}

// Diff prints the planned schema changes and the destructive ones in them.
func Diff(ctx context.Context) error {
	return atlas.Local().Diff(ctx)
}

// Apply prints the planned schema changes, asks for confirmation, then applies
// them.
func Apply(ctx context.Context) error {
	return atlas.Local().Apply(ctx)
}
