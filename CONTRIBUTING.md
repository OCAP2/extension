# Contributing

- [Maintainer context](docs/maintainer-context.md) traces recording, storage, and recovery contracts.
- [Comment hygiene](docs/comment-hygiene.md) covers rationale, directives, and format rules.
- [Agent workflows](docs/agent-workflows.md) describes roles and evidence handoffs.
- [Local test cases](docs/testkit.md) provides focused checks without starting ArmA.

Use the Go version in [go.mod](go.mod). Building the native extension and testing its C entry points require CGO and a C compiler for the target platform. See the [build commands](README.md#building) and [CI](.github/workflows).

## Running tests

Run `go vet ./...`, `go test ./...`, and `go test -race ./...` on a supported host. Use temporary files and loopback providers. Match the package coverage scope and combine statement counts across packages.

```sh
mkdir -p covdata
go test -tags=ocap_abi_test -cover -coverpkg=./... ./... -args -test.gocoverdir="$PWD/covdata"
go tool covdata textfmt -i=covdata -o=cover.out
go tool cover -func=cover.out
```

Use a fresh coverage directory for each run. The test tag enables a synthetic C callback to verify the native callback path. Report untested behavior and checks that need a live ArmA server or deployed database. For release builds, verify both the Windows DLL and Linux shared object and keep the exported C entry points stable.
