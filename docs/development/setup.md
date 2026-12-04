# Tsunagu setup

This page gets the server running and explains when the JVM sandbox is needed.
Commands assume you are in the Tsunagu repository root unless noted.

## Linux or macOS: Nix development shell

The flake supports Linux and macOS and provides the toolchain used by the
project: Go, Go tools, Java 21, Gradle, `buf`, `protoc`, `sqlc`, `gqlgen`,
SQLite, and other dependencies.

1. Install Git and Nix with flakes enabled.
2. Clone Tsunagu:

   ```sh
   git clone https://github.com/moku-project/Tsunagu.git
   cd Tsunagu
   ```

3. Enter the development shell:

   ```sh
   nix develop
   ```

4. Start the server:

   ```sh
   cd backend
   go run ./cmd/server
   ```

5. Open `http://localhost:6007/api/graphql/playground` to inspect the local
   GraphQL API. Keep the terminal open; press Ctrl+C to stop the server.

The server creates/uses local development data. Keep it separate from a
personal or production Tsunagu data directory.

## Windows and manual toolchain setup

The Nix flake does not define a Windows shell. For Windows development, use
WSL2 or install the toolchain manually. The project versions are declared in
`backend/go.mod` and `sandbox/build.gradle.kts`; the Nix flake is the easiest
way to get a consistent set of tools on supported systems.

Install Go 1.26 or newer for the backend. For sandbox or generated-code work,
also install JDK 21, Gradle 9, `buf`, `protoc`, `sqlc`, and `gqlgen`. Then use
the same clone and run commands above.

## When to build the sandbox

Basic Go changes can usually be developed with the server command above.
Extension-backed paths need the JVM sandbox available. From the repository
root, in the development shell:

```sh
cd sandbox
gradle test --no-daemon
gradle shadowJar
```

The Go server looks for the generated `sandbox-*-all.jar` under
`sandbox/build/libs` and Java through `JAVA_HOME` or `PATH`. Java 21 is
provided by the Nix shell. See the [sandbox guide](sandbox.md) for what the
jar contains and where extension behavior lives.

## Optional: Docker Compose

Docker Compose is an alternative way to run the server container:

```sh
docker compose up --build
```

The compose file publishes port 6007 and keeps server data, the extension
cache, and installed extensions in named volumes. It mounts `tsunagu.toml`
read-only. Use the Nix/local Go route when iterating on Go source; Docker is
most useful for container-specific changes.

## Check that the server is reachable

- GraphQL endpoint: `http://localhost:6007/api/graphql`
- GraphQL playground: `http://localhost:6007/api/graphql/playground`
- Moku Sync listener: port 6008 by default; not required for ordinary API
  development
- Extension sandbox RPC: loopback port 50051 by default; not required for
  changes that do not exercise extensions

If Moku cannot connect, confirm the server process is running and that Moku's
**Server URL** points to this instance. See [Moku integration](cross-repo.md).
