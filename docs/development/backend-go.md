# Go backend development

The backend is a Go module in `backend/`. Run Go commands from that directory;
the repository root itself is not the Go module root.

## The server entry point and packages

- `cmd/server/` parses flags, starts the service, and handles shutdown.
- `internal/server/` wires configuration, database access, GraphQL/REST APIs,
  background services, and the extension client together.
- Feature behavior is grouped in packages below `internal/` (for example
  `download`, `tracker`, `mokusync`, `backup`, and `localsource`).
- `internal/api/` adapts server behavior to GraphQL and REST.

When adding functionality, locate the package responsible for that domain and
follow its tests. Keep HTTP-specific details in the API layer and domain
behavior in the service package that owns it.

## Run and inspect the server

From the repository root, enter `nix develop`; then:

```sh
cd backend
go run ./cmd/server
```

The local GraphQL playground is normally
`http://localhost:6007/api/graphql/playground`. The server prints a ready
message with the URL. Stop it with Ctrl+C.

Configuration defaults and setting scopes are registered in
`internal/config/`. `tsunagu.toml` documents the user-facing options. Before
adding or changing a setting, determine whether it is read live, on sandbox
restart, or on full server restart.

## Run focused Go commands

From `backend/`:

```sh
go test ./internal/download
go test ./internal/api/graph
```

Replace the package path with the area you changed. Before opening a pull
request, run the CI-equivalent backend checks:

```sh
go build ./...
go vet ./...
go test ./...
```

Go's standard formatter is `gofmt`; format modified Go files before review.
The repository does not define a separate Go lint script in the root Makefile.

## Cross-platform behavior

The CI workflow cross-compiles the Go server for Windows, macOS, and Linux
architectures. The cross-compile check uses `CGO_ENABLED=0`; this does not
replace testing on the target operating system when behavior depends on
processes, filesystem semantics, networking, or platform-specific code.

For code embedded in the mobile application, inspect `backend/embedded/` and
the dependency pin under `mobile/`. The desktop executable in
`backend/cmd/server/` is not the only way the server package is consumed.

## Related guides

- [Architecture](architecture.md)
- [GraphQL API](graphql.md)
- [Database](database.md)
- [Testing](testing.md)
