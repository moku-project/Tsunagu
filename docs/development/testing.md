# Testing and validation for Tsunagu

Tsunagu's CI currently validates the Go backend and JVM sandbox in separate
jobs. Use the same checks locally; run a focused package test first when
iterating.

## Go backend checks

From the repository root, enter `nix develop`, then:

```sh
cd backend
go build ./...
go vet ./...
go test ./...
```

For a focused test, use its package path, for example:

```sh
go test ./internal/api/graph
go test ./internal/mokusync
```

## Sandbox checks

From the repository root, inside the development shell:

```sh
cd sandbox
gradle test --no-daemon
```

The Gradle test task compiles the sandbox and its shared proto sources. For a
local end-to-end extension test, also build the shaded jar with
`gradle shadowJar` and run the backend with Java 21 available.

## Which checks should I run?

| Change | Minimum useful validation |
|---|---|
| Go service behavior | Focused `go test`, then `go build ./...` and `go vet ./...` |
| GraphQL schema/resolver | `go test ./internal/api/graph`, then all backend checks |
| SQL/migration | Related package tests, then `go test ./...`; try migration from a previous schema |
| Kotlin sandbox | `gradle test --no-daemon` |
| Protobuf/gRPC contract | Go checks and Gradle tests |
| Cross-repository API behavior | Relevant Tsunagu checks and Moku's [frontend checks](https://github.com/moku-project/Moku/blob/main/docs/development/testing.md) |
| Packaging/Nix expression | `nix build .#tsunagu` |

CI also cross-compiles the Go server for Windows, macOS, and Linux
architectures. Local tests on the target operating system are still valuable
for process, filesystem, or network behavior.

## Manual API check

Start the server and open `http://localhost:6007/api/graphql/playground`.
Use the playground to confirm that the schema exposes the intended operation
and that representative inputs return the expected result. If the behavior is
for Moku, also exercise it through Moku; a successful GraphQL response alone
does not prove the user workflow is correct.

## Keep test data isolated

Use temporary test databases and directories. Avoid pointing tests at a
personal or production Tsunagu data directory. Before opening a pull request,
run `git status --short` and ensure generated binaries, jars, database files,
and package output are not included unintentionally.
