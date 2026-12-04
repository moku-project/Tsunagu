# Kotlin/JVM extension sandbox

The sandbox is a separate JVM process that loads compatible manga, anime, and
novel extensions. The Go server supervises it and calls it through gRPC; the
sandbox is not part of Moku's UI.

## Where to look

- Kotlin/JVM sources: `sandbox/src/main/kotlin/`
- Java compatibility sources: `sandbox/src/main/java/`
- Sandbox tests: `sandbox/src/test/kotlin/`
- Gradle build and protobuf plugin configuration:
  `sandbox/build.gradle.kts`
- Shared Go/JVM RPC contract: `proto/sandbox/v1/sandbox.proto`
- Go process supervision and client: `backend/internal/sandbox/`

The code includes compatibility layers for extension APIs. Before changing
those layers, trace how an extension call travels from the Go client to the
Kotlin implementation and check whether an existing test covers the behavior.

## Toolchain and tests

Use the repository's Nix shell for the expected JDK 21 and Gradle toolchain.
From the repository root:

```sh
nix develop
cd sandbox
gradle test --no-daemon
```

To build the executable/shaded sandbox jar:

```sh
gradle shadowJar
```

The Gradle build also reads the shared `../proto` source and generates the JVM
side of the RPC types. Do not edit generated protocol output by hand; change
the proto source and follow [the protocol guide](protocol.md).

## Running with the Go backend

The Go runtime looks for a built `sandbox-*-all.jar` under
`sandbox/build/libs` and a Java executable through `JAVA_HOME` or `PATH`.
Build the jar before manually testing extension-backed features. The
development shell sets Java 21.

When an error occurs, distinguish these cases:

- Server/API did not start: inspect Go server output and configuration.
- Sandbox process could not start: check the jar path and Java runtime.
- Sandbox started but an extension call failed: inspect the RPC/extension
  logs and the corresponding compatibility implementation.

The `NOTICE.md` and `THIRD_PARTY_LICENSES/` files describe upstream material
and license information. Preserve required notices when changing files
derived from or adapted from upstream projects.

## Test an extension behavior

1. Run the closest sandbox unit test.
2. Run the full Gradle test task.
3. Build the jar and exercise the feature through the Go server when the
   change affects process or RPC behavior.
4. If the behavior is exposed in Moku, check the client-facing flow too.

See [Testing](testing.md) and [Moku integration](cross-repo.md).
