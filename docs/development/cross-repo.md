# Moku–Tsunagu development

Moku and Tsunagu are separate repositories. Moku is the UI/client; Tsunagu
owns the HTTP API, stored data, extension services, and server-side behavior.

## Which repository should change?

- UI, reader/player interaction, client navigation, and presentation: Moku.
- Server behavior, database, authentication, extension execution, and
  downloads: Tsunagu.
- GraphQL shape or semantics: usually both.
- Go ↔ sandbox method/message contract: Tsunagu's Go client, `proto/`, and
  Kotlin/JVM service may all need coordinated changes.

For a feature-level map, see [Tsunagu architecture](architecture.md) and
[Moku architecture](https://github.com/moku-project/Moku/blob/main/docs/development/architecture.md).

## Run a local Tsunagu server beside Moku

This route keeps the server process in the Tsunagu development environment
and avoids asking Moku to launch an executable built from another checkout.

1. In a terminal, start Tsunagu using the
   [Tsunagu setup guide](setup.md). Keep it running at port 6007.
2. In a second terminal, start Moku with the
   [Moku setup guide](https://github.com/moku-project/Moku/blob/main/docs/development/setup.md).
3. If running the Tauri desktop app, turn **Auto-start server** off in
   **Settings → General** so Moku does not try to launch a second local
   server.
4. Set **Server URL** to `http://localhost:6007`.
5. Exercise the feature and inspect both Moku and Tsunagu logs.

This is usually the easiest path for GraphQL, UI, and end-to-end feature work.
Build the sandbox jar first if your change exercises extension-backed calls.

## Test Moku's managed-server behavior

If the change specifically involves Moku launching Tsunagu, build a server
executable and set `TSUNAGU_BIN` when launching the desktop app. The sandbox
runtime is located separately; see the [Moku desktop guide](https://github.com/moku-project/Moku/blob/main/docs/development/desktop.md)
and [sandbox guide](sandbox.md).

Moku's `flake.lock` pins the Tsunagu flake input. Entering Moku's Nix shell
does not switch it to the local Tsunagu checkout. Explicitly point Moku at a
local executable, or use the separate-server method above.

The Moku staging script expects a Tsunagu `dist/` tree. In the current
checkout, Tsunagu's `Makefile` invokes a root `./gradlew` that is not present,
so `make dist` is not a reliable setup route without resolving that mismatch.
Use the separate-server workflow unless you are specifically working on
staging/packaging.

## API coordination

For a GraphQL change:

1. Change and test the schema/resolver in Tsunagu.
2. Update the Moku query, TypeScript response shape, state, and UI behavior.
3. Run relevant checks in both repositories.
4. Link both pull requests and explain any merge order.

Moku's GraphQL operations are not generated from the schema. Keep client
nullability and defaults consistent with the server, and consider users who
may run a different server version from the client version.

## Other shared contract: sandbox RPC

Moku normally does not call the sandbox gRPC service directly. A change to
that protocol should update the protobuf source, generated Go code, Go-side
client, Kotlin service implementation, and relevant tests. See
[Protobuf and gRPC](protocol.md).
