# Tsunagu development handbook

This handbook is split into short topic guides. Follow the route for the work
you want to do, and return here when you need another part of the system.

## Pick a route

### New to Tsunagu or the toolchain

1. Read [How the services fit together](architecture.md).
2. Follow [First-time setup](setup.md).
3. Use [the contribution workflow](contributing.md) to choose work, branch,
   verify it, and open a pull request.
4. Read the topic guide that matches your change.

### Go backend contributor

Start with [Backend development in Go](backend-go.md). If your work touches
GraphQL or stored data, continue to [GraphQL](graphql.md) or
[database development](database.md).

### Extension or sandbox contributor

Start with [the JVM sandbox guide](sandbox.md). If you change a message or RPC,
also read [the protobuf/gRPC guide](protocol.md).

### Changing behavior used by Moku

Read [Moku–Tsunagu integration](cross-repo.md), and use the
[Moku development handbook](https://github.com/moku-project/Moku/blob/main/docs/development/README.md)
for client setup and UI checks.

## Topic guides

- [Library and source system redesign (product-review draft)](../design/library-system/README.md)
- [Setup by platform and development mode](setup.md)
- [Architecture and code map](architecture.md)
- [Go backend](backend-go.md)
- [GraphQL schema, resolvers, and generation](graphql.md)
- [SQLite migrations and sqlc](database.md)
- [Kotlin/JVM extension sandbox](sandbox.md)
- [Protobuf and gRPC contract](protocol.md)
- [Test and validation commands](testing.md)
- [Moku integration and local cross-repository work](cross-repo.md)
- [Issues, branches, and pull requests](contributing.md)
- [Nix, packaging, tools, and glossary](tools-and-packaging.md)

## At a glance

| You want to… | Start here |
|---|---|
| Start the local API | [Setup](setup.md) |
| Find where a server behavior lives | [Architecture](architecture.md) |
| Change a GraphQL field or operation | [GraphQL guide](graphql.md) |
| Change data storage or a query | [Database guide](database.md) |
| Change extension execution | [Sandbox guide](sandbox.md) |
| Change Go-to-JVM calls | [Protocol guide](protocol.md) |
| Run the checks expected by CI | [Testing guide](testing.md) |
| Build against a local Moku checkout | [Cross-repository guide](cross-repo.md) |
| Learn the main languages and tools | [Tools and packaging](tools-and-packaging.md) |

The root [contributor guide](../../CONTRIBUTING.md) is the quick start. This
handbook contains deeper project-specific notes.
