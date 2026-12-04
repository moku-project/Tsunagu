# Protobuf and gRPC protocol

The Go server and JVM sandbox communicate through gRPC. The shared Protocol
Buffers schema is the contract between them.

## Protocol source and generated outputs

- Source: `proto/sandbox/v1/sandbox.proto`
- Buf module configuration: `proto/buf.yaml`
- Go generation configuration: `proto/buf.gen.yaml`
- Generated Go types: `backend/internal/sandbox/gen/`
- JVM protobuf/gRPC generation: Gradle's protobuf plugin in
  `sandbox/build.gradle.kts`, which reads `../proto`
- Go-side use and client: `backend/internal/sandbox/`
- Kotlin-side service implementations: `sandbox/src/main/kotlin/tsunagu/grpc/`

## Change a message or RPC

1. Find both the Go call site and Kotlin service implementation.
2. Edit the `.proto` source, not generated output.
3. From the `proto/` directory, regenerate Go code:

   ```sh
   buf generate
   ```

   Buf uses the plugins configured in `buf.gen.yaml`; it may download remote
   plugins on first use.
4. Run sandbox tests/build so Gradle regenerates and compiles the JVM side:

   ```sh
   cd ../sandbox
   gradle test --no-daemon
   ```

5. Update both implementations and tests, then run Go backend checks.
6. Inspect generated diffs and confirm both sides agree on field names,
   optionality, and behavior.

The Go and Kotlin processes may be built separately, so a protocol change
needs both sides updated. Consider compatibility when a new backend can
encounter an older or differently packaged sandbox.

## Related guides

- [Sandbox implementation](sandbox.md)
- [Go backend](backend-go.md)
- [Testing](testing.md)
