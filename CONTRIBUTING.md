# Contributing

You need Go 1.26 or newer. A change to flags, output or extraction behaviour
updates [`docs/`](docs/) in the same pull request.

## Build and test

```bash
go build ./... && go vet ./... && go test ./...
OUT=out scripts/extract-fixtures.sh            # every fixture
OUT=out scripts/extract-fixtures.sh dispatch   # one fixture
```

`go test ./...` does not build the [fixtures](docs/extraction.md#fixtures),
because each is its own module; a fixture is a directory under `fixtures/`
with a `go.mod`, one or two levels deep (`kafka/producer`). Some tests load
fixtures that depend on real router and Kafka libraries, so they need the
module proxy or a filled module cache. `extract-fixtures.sh` builds
`bin/pc-fe` and `bin/cgfstat`, extracts each fixture twice into
`$OUT/<fixture>` (default `out`, replaced on every run) and fails unless both
runs are byte-identical.

A new fixture that uses a third-party library pins it in its own `go.mod` at
a version whose `go` line CI's Go can build (1.26), and commits its `go.sum`.

## Protobuf

`proto/` is an exact copy of `proto/` in the engine repository, which is the
original (`cgf.proto`, `summary.proto`, `cgstore.proto`, `flowir.proto`).
`proto/PROTO_VERSION` names the version, or the commit, of the engine that it
was copied from.

```bash
CANON=../panopticode/proto scripts/check-proto.sh   # compare proto/ with an engine checkout
scripts/genproto.sh                                 # regenerate internal/{cgfpb,summarypb,cgstorepb,flowirpb}
```

`check-proto.sh` reads `CANON` (default `../panopticode/proto`). On any
difference, also in a comment, it prints the difference and the steps to copy
the files again, and exits 1. When `CANON` does not exist it says so and exits 0.

`genproto.sh` needs `protoc` and `protoc-gen-go` on `PATH`. Use the versions
named in the header of `internal/cgfpb/cgf.pb.go`; then regenerating without
a `.proto` change produces no diff.

## CI

[`ci.yml`](.github/workflows/ci.yml) runs on every push and pull request, on
Ubuntu with Go 1.26: build, vet and test; `go build ./...` in each fixture
module; `scripts/extract-fixtures.sh`; `scripts/check-proto.sh`. CI checks
out no engine, so the drift check skips there, and so does the test that
compares `internal/frameworks/testdata/http-canon-vectors.json` with the
engine's `testdata/http-canon-vectors.json`; run both locally before
changing `proto/` or the canonical HTTP path.
