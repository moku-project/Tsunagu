# Tsunagu tools and packaging

This page explains the main languages and build tools in plain language, then
points to the relevant project commands.

## Tools used in this repository

| Tool or language | Role here | Learn more |
|---|---|---|
| Git | Tracks changes and supports branches and pull requests | [Git book](https://git-scm.com/book/en/v2) |
| Go | Main HTTP server, API, database access, and background services | [A Tour of Go](https://go.dev/tour/) · [Go docs](https://go.dev/doc/) |
| Kotlin/JVM | Extension loader, compatibility code, and gRPC server | [Kotlin docs](https://kotlinlang.org/docs/home.html) |
| Gradle | Builds/tests Kotlin and generates JVM-side protobuf code | [Gradle manual](https://docs.gradle.org/current/userguide/userguide.html) |
| GraphQL | Client-facing API contract used by Moku | [GraphQL learn](https://graphql.org/learn/) · [gqlgen](https://gqlgen.com/) |
| SQLite | Embedded database for library and server data | [SQLite docs](https://www.sqlite.org/docs.html) |
| sqlc | Generates typed Go database accessors from SQL inputs | [sqlc docs](https://docs.sqlc.dev/en/latest/) |
| Protocol Buffers/gRPC | Defines and transports Go ↔ sandbox calls | [Protobuf](https://protobuf.dev/) · [Buf](https://buf.build/docs/) · [gRPC](https://grpc.io/docs/) |
| Nix | Provides a repeatable dev shell and package expressions | [Nix flakes](https://nixos.wiki/wiki/Flakes) |
| Docker Compose | Runs the server with container-specific configuration | [Compose docs](https://docs.docker.com/compose/) |

The `nix develop` shell provides the project's Go, JDK 21, Gradle, `buf`,
`protoc`, `sqlc`, `gqlgen`, SQLite, and other tools. See [Setup](setup.md).

## Build a Nix package

From the Tsunagu root:

```sh
nix build .#tsunagu
```

This is a useful local packaging smoke test. The project also has Docker
configuration (`docker/Dockerfile` and `docker-compose.yml`); use
`docker compose up --build` for container-specific work.

## Distribution bundle caveat

The root `Makefile` defines `dist`, `dist-full`, `dist-slim`, and zip targets.
In the current checkout, `make dist` calls `./gradlew`, but neither the
repository root nor `sandbox/` contains that wrapper script. The target also
copies a fixed sandbox jar filename. As a result, do not rely on `make dist`
as a clean first-time contributor setup without first resolving the build
script/tooling mismatch.

The Moku `scripts/stage-sidecar.sh` currently expects the `dist/sandbox`
output from that target. For ordinary feature development, run the Go server
directly and build the sandbox with `gradle shadowJar` as needed. If working
on distribution packaging, verify the `Makefile`, Gradle wrapper, and artifact
names together, and report any mismatch in the relevant issue/PR.

## Glossary

- **Backend:** server-side code; here, the Go server.
- **gRPC:** a method-call protocol used between the Go server and JVM sandbox.
- **Migration:** a versioned database change that upgrades an existing
  database.
- **Resolver:** Go code that implements a field or operation in GraphQL.
- **Sandbox:** the separate JVM process that loads and runs compatible
  extensions.
- **Schema:** a definition of available fields, messages, or database shape,
  depending on context.
- **Generated code:** code produced from schema, SQL, or protocol definitions;
  edit the source and regenerate it.

## Continue learning

- [Architecture](architecture.md)
- [Go backend](backend-go.md)
- [GraphQL](graphql.md)
- [Database](database.md)
- [Sandbox](sandbox.md)
- [Protobuf/gRPC](protocol.md)
- [Testing](testing.md)
