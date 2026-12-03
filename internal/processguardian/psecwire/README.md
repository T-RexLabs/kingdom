# PSEC FlatBuffers Bindings

`ProcessSecurityEnvironment.fbs` is the complete Microsoft MXC v1.1.0 schema at commit `c66201839d63cae2239db5e92f1f1d6076cf5181`, vendored with its MIT license. The pinned schema has SHA-256 `736cacef37a6c97a0cb97c7132da462a3b51811fca8f1e4076cac51085dfa516`. [Upstream schema](https://github.com/microsoft/mxc/blob/c66201839d63cae2239db5e92f1f1d6076cf5181/external/windows-sdk/ProcessSecurityEnvironment.fbs)

Regenerate the Go bindings in this directory with `flatc` 25.9.23, matching the FlatBuffers Go runtime in `go.mod`. [FlatBuffers 25.9.23](https://github.com/google/flatbuffers/releases/tag/v25.9.23)

```sh
flatc --go --gen-onefile --gen-object-api --go-namespace psecwire ProcessSecurityEnvironment.fbs
gofmt -w ProcessSecurityEnvironment_generated.go
```

Run `go test ./internal/processguardian -run '^TestWindowsSandboxPolicyEncoding$'` from the repository root to verify the generated policy fields on any supported development host.
