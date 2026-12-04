# Contributing to Tsunagu

Tsunagu is Project Moku's Go server, with a Kotlin/JVM sandbox for compatible
extensions. Its development guides are split by subsystem so you can focus
on the part you are changing.

## Choose your starting point

- **New to the project or its tools:** start with the
  [development handbook](docs/development/README.md), then read
  [architecture](docs/development/architecture.md) and
  [setup](docs/development/setup.md).
- **Go server work:** read [Backend development](docs/development/backend-go.md).
- **GraphQL contract changes:** read the
  [GraphQL guide](docs/development/graphql.md).
- **Database changes:** read the
  [database and migration guide](docs/development/database.md).
- **Extension runtime changes:** read the
  [sandbox guide](docs/development/sandbox.md).
- **Go/JVM RPC changes:** read the
  [protobuf/gRPC guide](docs/development/protocol.md).
- **Working with Moku:** read
  [Moku–Tsunagu integration](docs/development/cross-repo.md) and the
  [Moku handbook](https://github.com/moku-project/Moku/blob/main/docs/development/README.md).

## Quick setup

On Linux or macOS, the Nix shell provides the Go, Java, Gradle, protobuf,
GraphQL, and SQL tools used by the project:

```sh
git clone https://github.com/moku-project/Tsunagu.git
cd Tsunagu
nix develop
cd backend
go run ./cmd/server
```

The local GraphQL playground is normally at
`http://localhost:6007/api/graphql/playground`. See
[setup by platform](docs/development/setup.md) for Windows, Docker, and
sandbox setup.

## Quick checks

For Go backend changes, from the repository root:

```sh
cd backend
go build ./...
go vet ./...
go test ./...
```

For JVM sandbox changes:

```sh
cd sandbox
gradle test --no-daemon
```

See the [testing guide](docs/development/testing.md) for focused checks,
protocol changes, packaging, and manual API verification.

## Contribution basics

Search issues and pull requests before starting. For a broad feature or a
change to behavior, open or comment on an issue to confirm the approach.
Tsunagu has no documented branch/commit naming convention or contribution
templates; keep the change focused and explain what you tested.

Schema, SQL, and protobuf are source definitions for generated code. Do not
hand-edit generated files. Follow the relevant topic guide, regenerate, and
inspect the full diff. Link related Moku work when a client-facing contract
changes.

For the full fork/branch/PR workflow and checkpoints, see
[contributing workflow](docs/development/contributing.md).

## Keep learning

[Tools and packaging](docs/development/tools-and-packaging.md) explains Go,
Kotlin/JVM, Gradle, GraphQL, SQLite, sqlc, Protocol Buffers, gRPC, Nix, and
Docker Compose, with official learning links.
