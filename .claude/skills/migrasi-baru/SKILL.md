---
name: migrasi-baru
description: Add a database schema change to fms-be as a new dbmate migration, then regenerate sqlc. Use for any new table, column, index, constraint or data fix in Postgres, and when someone says "migrasi", "ubah skema", "tambah kolom". Never edit an existing migration.
---

# Migrasi baru

Rules: `.claude/rules/sql.md`. A hook refuses edits to migrations already on `origin/main` and to `internal/dbgen/`.

1. Create the file: `make migrate-new name=fmsbe_<what>` (lower case, digits, underscores). It lands in `db/migrations/<timestamp>_fmsbe_<what>.sql` and runs once per site schema, so write table names without a schema. Tables of accounts, roles and sites live in `db/core/`: create that file by hand, same name format. `db/link/site-link.sql` holds the views a site has on `core`.
2. Write both parts:
   - `-- migrate:up`: start with a comment saying why (issue number, decision). Data fixes first (for example delete duplicates), then constraints and indexes, so the migration also passes on a filled prod database.
   - `-- migrate:down`: the exact reverse. A data delete cannot be undone: say so in a comment.
3. Watch out:
   - `telemetry` (and any other TimescaleDB hypertable): a unique index must include the time column.
   - A big table: `CREATE INDEX` locks writes. Say in the PR how long it may take on prod data.
   - New `NOT NULL` column on a filled table needs a default or a backfill in the same file.
   - River tables are not dbmate files (`migrate up` creates them).
4. Apply and regenerate: `make migrate`, then `make gen`, then `make gen-check` (must be empty).
5. Queries go in `db/queries/*.sql`; only `*repository.go` files use `dbgen`.
6. Test: get a test slot (`make test-env N=<n>`), then run the tests of the packages that use the changed tables with the two printed `TEST_*` values set (without them DB tests skip silently). Also run the migration on a copy of real data when one is available, since that is where duplicate or NULL rows show up.
7. Behaviour differs from the old backend? Parity: skill `parity`, and the difference needs Abel's OK (`question` issue).

Down migration tested? Say so in the PR. Not tested: write "belum dites" with the reason.
