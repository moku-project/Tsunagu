# Database development

Tsunagu stores server state in SQLite. Database schema changes must work for
both fresh installations and existing user databases.

## Where database changes live

- Versioned schema changes: `backend/internal/db/migrations/`
- SQL inputs: `backend/internal/db/queries/`
- sqlc configuration: `backend/sqlc.yaml`
- Generated Go query code: `backend/internal/db/sqlcgen/`
- Database wiring and repositories: `backend/internal/db/` and the feature
  package that owns the data

## Add a schema change

1. Inspect the latest numbered migration and the affected queries.
2. Add a new migration with the next sequence number. Do not edit an
   already-released migration; users may already have applied it.
3. Update or add queries in `internal/db/queries/`.
4. From `backend/`, regenerate sqlc output:

   ```sh
   sqlc generate
   ```

5. Inspect generated Go changes and update the code that calls the generated
   query methods.
6. Run focused database/feature tests, then the backend test suite.

The `nix develop` shell provides `sqlc`. If you run it outside Nix, use a
version compatible with `backend/sqlc.yaml`.

## Migration testing

Test more than the fresh-database case:

- Start with a new temporary database and confirm the latest schema works.
- When feasible, start with the prior schema version and confirm the new
  migration upgrades it without losing data.
- Check constraints, indexes, defaults, and nullable behavior for existing
  rows.
- Test rollback/recovery assumptions only where the migration code supports
  them; do not assume a migration can be reversed.

Avoid testing against your normal Tsunagu data directory. Keep temporary test
data outside the repository or in an ignored build/data directory.

## Related guides

- [Go backend](backend-go.md)
- [GraphQL API](graphql.md)
- [Testing](testing.md)
