# GraphQL API development

GraphQL is the main API used by Moku. Tsunagu defines the schema and implements
its fields in Go; Moku keeps its operations and response types in its own
repository.

## Important files

- Schema: `backend/internal/api/graph/*.graphqls`
- gqlgen configuration: `backend/gqlgen.yml`
- Resolver implementations: `backend/internal/api/graph/*.resolvers.go`
- Generated execution code: `backend/internal/api/graph/generated.go`
- Generated model types: `backend/internal/api/graph/model/models_gen.go`
- GraphQL tests: `backend/internal/api/graph/*_test.go`

The API is served at `POST /api/graphql`; local development also exposes a
playground at `/api/graphql/playground`.

## Change a field or operation

1. Find the schema type or operation and check related resolver and tests.
2. Update the schema definition.
3. Implement the behavior in the resolver, delegating to the owning internal
   service package.
4. Regenerate gqlgen output from the `backend/` directory:

   ```sh
   gqlgen generate
   ```

5. Inspect the generated diff; do not hand-edit `generated.go` or
   `models_gen.go`.
6. Add/update tests and run:

   ```sh
   go test ./internal/api/graph
   ```

7. If Moku consumes the change, coordinate its operation and UI behavior.
   See [Moku–Tsunagu integration](cross-repo.md).

The Nix development shell includes `gqlgen`. If running without Nix, use a
generator version compatible with `backend/go.mod` and the checked-in
configuration.

## Compatibility considerations

Moku and Tsunagu can be updated at different times. Be careful with required
fields, nullable values, enum additions, and renamed/removed fields. Prefer
additive changes when possible; state defaults and nullability clearly.

Moku does not generate TypeScript bindings from this schema. A schema change
alone does not update Moku's query strings or TypeScript response types.

## Related guides

- [Go backend](backend-go.md)
- [Moku integration](cross-repo.md)
- [Testing](testing.md)
