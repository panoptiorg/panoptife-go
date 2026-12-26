<img src=".github/logo.svg" alt="panoptife-go logo" width="126" height="126">

# panoptife-go

**The part of [Panopticode][core] that reads Go code.**

[![CI](https://github.com/panoptiorg/panoptife-go/actions/workflows/ci.yml/badge.svg)](https://github.com/panoptiorg/panoptife-go/actions/workflows/ci.yml)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

`pc-fe` reads a Go module and writes facts about it for the
[panopticode][core] engine. `panopticode scan` starts `pc-fe` by itself, so you
only install it. Call `pc-fe` yourself for `panopticode taint` and for your own
tools.

It always writes CGF, the input of `taint`. With `--flow-ir` it also writes
Flow IR, the input of `scan`. It recognises these boundaries between services:
gRPC (`protoc-gen-go-grpc`), GraphQL (`gqlgen`), HTTP servers (`net/http`, chi
v5, gin, echo v4, gorilla/mux) and `net/http` clients, and Kafka topics
(segmentio/kafka-go, IBM/sarama, twmb/franz-go). `taint` joins services at all
of them. `scan` joins them at gRPC, and starts at each function that handles an
HTTP request, whichever router calls it.
[How extraction works](docs/extraction.md) has the details and the limits.
More on [panopti.org](https://panopti.org).

## Install

You need Go, because `pc-fe` loads packages with the `go` command. Install
`pc-fe`, `cgfdump` and `cgfstat` with `go install`:

<!-- x-release-please-start-version -->
```bash
go install github.com/panoptiorg/panoptife-go/cmd/...@v1.0.0
export PATH="$PATH:$(go env GOPATH)/bin"
```

Or take the tarball of a
[release](https://github.com/panoptiorg/panoptife-go/releases) (Linux and macOS,
amd64 and arm64), then put the folder that it makes on your `PATH`:

```bash
platform=darwin_arm64   # or darwin_amd64, linux_amd64, linux_arm64
base=https://github.com/panoptiorg/panoptife-go/releases/download/v1.0.0
file=panoptife-go_1.0.0_$platform.tar.gz
curl -fLO $base/$file -O $base/SHA256SUMS
shasum -a 256 -c --ignore-missing SHA256SUMS
tar -xzf $file
```
<!-- x-release-please-end -->

The Go on your `PATH` must be at least as new as the `go` line of the module,
and not newer than the Go that built `pc-fe` (`pc-fe --version` shows it). For a
newer module, run `go install` again with a newer Go.

Go must be able to get the dependencies of the module. For private modules, set
`GOPROXY` and `GOPRIVATE` as for `go build`. Use `pc-fe` 1.0.0 with engine 1.0.0: `scan` needs it.
`taint` of 1.0.0 also reads the CGF that older frontends wrote.

## Quickstart: scan a service

You need [`panopticode`][core] and `pc-fe` on your `PATH`. The engine repository
has a small system to try:

```console
$ git clone https://github.com/panoptiorg/panopticode
$ cd panopticode/examples/shop
$ panopticode scan orders
orders: 12 routes, 11 strong, 3 API methods

gRPC orders.Server.ListOrders  (server.go:128)
  sql    store.go:49  <- Page.SortBy
  log    server.go:136  <- Status  [checked]
…
```

The request field `Page.SortBy` goes into the text of an SQL statement. The
[engine README][core] tells what you can do with the results.

## Quickstart: taint across services

This path calls `pc-fe` directly. It needs Go 1.26 or newer and `jq`.
`fixtures/` holds small services that call each other: a GraphQL resolver in
`federation` calls `backend` over gRPC, and `backend` calls `downstream`, which
runs SQL. Build the facts, from a checkout of this repository:

```bash
go build -o bin/pc-fe ./cmd/pc-fe
for r in federation backend downstream; do bin/pc-fe build fixtures/$r --out out/cgf/$r; done
```

Then run the engine over the three folders. This example takes the catalog from
an engine checkout next to this one:

```console
$ panopticode taint --catalog ../panopticode/catalog.example.toml \
    --cgf out/cgf/federation --cgf out/cgf/backend --cgf out/cgf/downstream > chains.json 2> taint.log
$ jq -r '.[] | select(.source_fn | test("accountResolver\\).Archive"))
    | .route.hops[] | [.kind, .repo, .callee // .func] | @tsv' chains.json | column -t
source    example.com/federation  (*example.com/federation/graph.accountResolver).Archive
call      example.com/federation  (*example.com/federation/graph.Account).GetAccountNumber
boundary  example.com/federation  pb.Account/Archive
boundary  example.com/backend     pb.Ledger/Record
sink      example.com/downstream  (*example.com/downstream/store.Storage).Selectx
```

A GraphQL argument crosses two gRPC calls to a SQL query in a third service.

## Documentation

[Command line](docs/cli.md), [how extraction works](docs/extraction.md),
[Flow IR](docs/flow-ir.md) and the [CGF schema](proto/cgf.proto).

## Contributions

Are welcome; see [CONTRIBUTING.md](CONTRIBUTING.md). Licensed under
[Apache-2.0](LICENSE). Other parts of Panopticode: the [engine][core] and the
[TypeScript and Svelte frontend][ts].

[core]: https://github.com/panoptiorg/panopticode
[ts]: https://github.com/panoptiorg/panoptife-ts
