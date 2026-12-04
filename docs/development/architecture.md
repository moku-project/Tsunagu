# Tsunagu architecture and code map

Tsunagu is the server-side part of Project Moku. Its Go process owns the HTTP
API, database, library services, downloads, synchronization, and lifecycle
management. It can start a separate JVM process for compatible extensions.

## Request and service flow

```text
Moku desktop or WebUI
        │ GraphQL / HTTP (port 6007)
        ▼
Go server (backend/cmd/server)
        ├── GraphQL and REST endpoints
        ├── SQLite and media/source services
        ├── Moku Sync listener (port 6008 by default)
        └── supervised gRPC client
                    │ loopback gRPC (port 50051 by default)
                    ▼
             Kotlin/JVM sandbox
```

The server can serve the Moku WebUI as well as API clients. The WebUI is not
the backend itself. Extension source execution is isolated in the sandbox;
the protocol between the Go server and JVM process is defined in `proto/`.

## Where to look

| Concern | Directory |
|---|---|
| Server executable and command-line flags | `backend/cmd/server/` |
| Service wiring and server lifecycle | `backend/internal/server/` |
| GraphQL schema and resolvers | `backend/internal/api/graph/` |
| REST endpoints | `backend/internal/api/rest/` |
| Database access | `backend/internal/db/` |
| Extension process supervision and RPC client | `backend/internal/sandbox/` |
| Sync behavior | `backend/internal/mokusync/` and `backend/internal/sync/` |
| Library and local media | `backend/internal/library/` and `backend/internal/localsource/` |
| Downloads and media pipelines | `backend/internal/download/`, `backend/internal/streamresolve/`, `backend/internal/epub/` |
| Shared extension protocol | `proto/sandbox/v1/sandbox.proto` |
| JVM extension loader and compatibility shims | `sandbox/src/main/kotlin/` and `sandbox/src/main/java/` |
| Sandbox tests | `sandbox/src/test/kotlin/` |
| Gomobile dependency pin for embedded backend builds | `mobile/` |
| Toolchain and Nix packages | `flake.nix` and `nix/` |

The `mobile/deps.go` file is a tools-build-tagged dependency pin: it keeps the
embedded backend dependencies in the module used by Moku-Mobile's build
script. It is not the regular server entry point.

## A useful feature-tracing loop

For a server feature:

1. Find the API surface in `backend/internal/api/graph/` or `rest/`.
2. Follow the resolver or handler to the domain package under
   `backend/internal/`.
3. Follow persistence to the database package and its SQL/migration inputs.
4. Check whether the flow calls an extension through
   `backend/internal/sandbox/`.
5. Find the package's tests and extend them for the behavior change.
6. If Moku consumes the API, check the client adapter and its behavior too.

The server is assembled in `backend/internal/server/`; avoid putting new
feature behavior directly in the executable package when an internal service
package owns it.

## HTTP and process details

The default API bind is port 6007. GraphQL is under `/api/graphql`, and REST
endpoints share the same server. Moku Sync uses a separate listener (port 6008
by default). The sandbox is a separate local process reached over gRPC.

When Tsunagu is launched by Moku, the parent can set
`TSUNAGU_EXIT_WITH_STDIN=1` and hold a pipe open. Closing that pipe requests a
graceful server shutdown. This behavior is opt-in so systemd and container
launches are not affected by stdin being closed from the start.

Configuration and defaults live under `backend/internal/config/`; the sample
configuration is `tsunagu.toml`. Read the config registry and server startup
path before changing whether an option is live or requires a restart.

## Related guides

- [Go backend](backend-go.md)
- [GraphQL API](graphql.md)
- [Database](database.md)
- [Sandbox](sandbox.md)
- [Protobuf/gRPC](protocol.md)
- [Moku integration](cross-repo.md)
