# Command-line reference

This repository builds three commands: `pc-fe` (the extractor), and two
tools for inspecting its output, `cgfdump` and `cgfstat`. How extraction
works is described in [extraction.md](extraction.md).

## pc-fe build

```text
pc-fe build <module-dir> [flags]
```

Takes exactly one argument, the directory of a Go module (the one holding
`go.mod`); a directory that does not exist, or is not in a Go module, is an
error. There is no config file. `pc-fe --version` (or `-version`, as in
`cgfdump` and `cgfstat`) prints the version and
the Go toolchain it was built with, e.g. `pc-fe v1.0.0 (go1.26.0)`
(`(devel)` for a local build).

### Output

One `.pb` file per Go package that has at least one emitted function or
contract, named after the package path with `/`, `\` and `:` replaced by `_`
(`example.com_backend_app.pb`). Each file is a deterministic binary
`CgfPackage` message from [proto/cgf.proto](../proto/cgf.proto) with
`language = "go"` and `schema_version = 3`. `commit_sha` is the `HEAD` of the
git repository containing the module, or empty outside git. `Span.file` is
relative to the directory given to `pc-fe build`, with `/` separators, so the
same checkout gives the same CGF wherever it sits on disk; a file outside that
directory keeps its absolute path.

The output directory is created if needed but never emptied. Files from an
earlier run whose package no longer exists remain, and the core loads every
`*.pb` in the directory. Extract into a new or emptied directory.

On success `pc-fe` prints one line to stdout:

```text
repo=example.com/backend commit=22817b1b packages=3 functions=23 out=out/cgf/backend
```

In `--mode mr` a line `mr base=<sha> head=<sha> changed_files=<n> changed_fns=<n>`
precedes it. Everything else goes to stderr: a `pc-fe timing:` line, the
`opaque:` census, the HTTP and Kafka census lines, and the warnings listed in
[extraction.md](extraction.md#warnings):

```text
http-calls: 4 sites, resolved_path=4, dynamic_base=3, unknown_method=1, eval_budget=0
topics: produce=6 (resolved 5, from_param 1, from_config 0, other 0) consume=0 (resolved 0, from_param 0, from_config 0, other 0) cells=3 eval_budget=0
http-routes: 19 routes (chi=6 echo=2 gin=3 gorilla=4 net/http=4) handlers_unresolved=0 prefixes_unresolved=0 eval_budget=0
```

Each is printed only when its flag is on.

### Flags

Boolean flags take `--flag` or `--flag=false`. A flag that defaults to on is
turned off only with `=false` (`--field-paths=false`); `--field-paths false`
fails, because `false` is read as a second argument.

Input and output:

| flag | default | meaning |
|---|---|---|
| `--scope` | `./...` | comma-separated `go/packages` patterns, relative to the module dir. Only these packages are analysed |
| `--out` | `<module-dir>/../output/cgf/<module path, sanitized>` | output directory; see above |
| `-v`, `--verbose` | `false` | print per-package load errors, one `wrote <file> (<n> functions)` line per file, and the cgstore write line |
| `--allow-missing-scope` | `false` | continue when a `--scope` pattern that is a literal import path loaded nothing. Wildcard and relative patterns (`./...`, `./x`) are never checked |
| `--include-mocks` | `false` | build and emit mock packages instead of dropping them. Mock files (`*_mock.go`, `zzz_*`, or a generated-code header of mockgen, mockery, minimock, counterfeiter or moq) are excluded either way |
| `--mock-paths` | `mock,mocks` | path segments that mark a mock package. Each entry must be a single segment |
| `--pb-paths` | `pb,api` | path segments that mark a generated protobuf package: the import path contains `/<seg>/` or ends in `/<seg>`. Each entry must be a single segment. Controls remote-call recognition, stream ports, getter canonicalisation and which handler parameters are untrusted |
| `--require-contracts` | `false` | exit 3 when no boundary was extracted: no gRPC method, GraphQL field, HTTP route or message consumer, and no remote call, HTTP client or Kafka topic site. With `--flow-ir` or `--http-seed-request`, a [handler without a route](extraction.md#http-routes) counts too. The CGF and the Flow IR are written first |

`--pb-paths` and `--mock-paths` replace their default list. To add a segment,
repeat the defaults: `--pb-paths=pb,api,gen,proto`.

Merge-request mode:

| flag | default | meaning |
|---|---|---|
| `--mode` | `main` | `main` or `mr`. `mr` also writes `manifest.json` to `--out` |
| `--base`, `--head` | none | commits to diff in `mr` mode; both required there |

In `mr` mode the working tree is extracted as usual; `manifest.json` lists the
files changed between `--base` and `--head` (`git diff`) and the emitted
functions declared in them: `{mode, base, head, changed_files[], changed_fns[{iid, bid, fqn, file}]}`.
`pc-fe` warns if the checked-out `HEAD` is not `--head`. The core ignores the
manifest when loading CGF.

Flow IR. The Flow IR is a second output, the input of `panopticode scan`. It
says more about the code than CGF does; [flow-ir.md](flow-ir.md) lists what.
The CGF is the same, byte for byte, with and without `--flow-ir`.

```text
pc-fe build . --out out/cgf --flow-ir out/flow
```

| flag | default | meaning |
|---|---|---|
| `--flow-ir` | empty | also write the Flow IR to this directory, one file for each CGF package file, with the same name. All its [parts](flow-ir.md#parts) are on |
| `--library-calls` | empty | with `--flow-ir`: files that say which library functions call a method of an argument. They add to the built-in list. See [flow-ir.md](flow-ir.md#library-calls) |
| `--reads` | empty | with `--flow-ir`: files that name library packages and functions that only read their arguments. They add to the built-in list. See [flow-ir.md](flow-ir.md#reads) |
| `--never-build-tags` | empty | with `--flow-ir`: build tags that no binary of this repository is built with, for example `integration,e2e`. Code that only these tags add cannot be the target of an interface call |
| `--extra-build-tags` | empty | with `--flow-ir`: custom build tags that the binaries can be built with, more than the tags that the files of the repository use. All other custom tags count as off |
| `--flow-ir-without` | empty | for work on the frontend: parts to switch off, by name. An unknown name is an error. When a part needs one that you switch off, switch off both |

The frontend does not delete files in the `--flow-ir` directory. Write into a
new or emptied directory.

Call graph:

| flag | default | meaning |
|---|---|---|
| `--dispatch` | `vta` | `vta` (variable type analysis, precise, whole-program), `cha` (class hierarchy analysis, faster, more targets), or `off` (no call graph: interface and function-value calls get no targets) |
| `--cgstore` | empty | directory for call-graph snapshots. Empty or `off` disables it. With `--flow-ir` a snapshot is written but not replayed. See [extraction.md](extraction.md#call-graph-cache-cgstore) |
| `--dep-impls` | `true` | an interface call that dispatch cannot resolve gets the methods that dependency modules declare for it, when there are 1 to 10 of them (not for an interface of the standard library). `=false` restores the previous emission: such a call has no target. Part of the cgstore key. See [extraction.md](extraction.md#targets-in-dependency-modules) |
| `--dep-bodies` | `false` | build the SSA bodies of dependency packages before the call graph, so VTA sees flows that run through them. The emitted functions stay the same. About double the SSA and call-graph time. Part of the cgstore key. See [extraction.md](extraction.md#targets-in-dependency-modules) |

Value-flow emission. Defaults reproduce the CGF the core's tests expect;
every one of these changes the CGF bytes and is part of the cgstore key.

| flag | default | meaning |
|---|---|---|
| `--field-paths` | `true` | field paths up to depth 2 on flow vertices (`req.Number` rather than `req`); trivial protobuf getters become field projections |
| `--closure-flow` | `true` | closure free variables become extra parameters, bound where the closure is created |
| `--container-writes` | `true` | `m[k] = v` and `ch <- v` flow into the map or channel |
| `--library-writeback` | `true` | at a call with no emitted body, pointer, slice, map and channel arguments can receive the call's writes (used by the core's `[[propagators]]` catalog rules) |
| `--heap-slots` | `false` | struct fields become program-wide heap cells joining writers and readers; also channel sends, `select` and `copy` |
| `--heap-slots-scope` | `chan` | with `--heap-slots`: `chan` (channel-typed fields only) or `all` |
| `--heap-iface-narrow` | `false` | with `--heap-slots`: tag interface-typed cells with the concrete type so the core can drop impossible pairings |
| `--heap-iface-identity` | `true` | with `--heap-iface-narrow`: both sides' tags hash the type's identity (aliases resolved, parameter names dropped), so a write whose value is alias-typed still reaches a reader asserting the aliased type. `=false` restores the previous spelling-based tags, which cut such true flows and, inside generic instances, changed with build order |
| `--heap-iface-drop` | `false` | with `--heap-slots`: never create cells for interface-typed fields. Experimental; loses real flows |
| `--byref-out` | `false` | out-slots for every pointer, slice and map parameter and receiver (and channel, with `--container-writes`), plus the caller-side back-edge |
| `--error-results` | `false` | record which call results are `error`-typed (`CallSite.error_results`), for the core's `--no-error-leaf` |
| `--error-results-strict` | `false` | with `--error-results`: also drop the whole-tuple alias for multi-result calls |

HTTP and Kafka. Each `true` default is turned off with `=false`, which
reproduces the CGF of a `pc-fe` without the feature byte for byte; each is part
of the cgstore key. See [extraction.md](extraction.md#http-routes).

| flag | default | meaning |
|---|---|---|
| `--canonical-instance-ids` | `true` | name and hash a generic instance (and functions nested in it) from its type arguments' identity — aliases resolved, parameter names dropped — so the same commit always yields the same CGF. `=false` restores the previous names and iids, which depended on which package instantiated the generic first in the parallel build; see [extraction.md](extraction.md#6-identity) |
| `--surface-reads` | `true` | a load of `Body`, `Form`, `PostForm`, `MultipartForm`, `Header`, `Trailer`, `URL`, `Host` or `RequestURI` of a `*net/http.Request` gets a synthetic `read:net/http.Request.<Field>` call site whose result flows into the loaded value, so a catalog source rule can name it |
| `--http-routes` | `true` | router registrations (`net/http` `ServeMux` incl. Go 1.22 patterns, chi v5, gin, echo v4, gorilla/mux) become `Endpoint{HTTP}` and `HttpRoute` facts bound to their handlers |
| `--http-calls` | `true` | `net/http` client calls get an extra synthetic `http:<METHOD> <path>` site that the core links to a route |
| `--topic-cells` | `true` | Kafka produce and consume calls (segmentio/kafka-go, IBM/Shopify sarama, twmb/franz-go) whose topic resolves become heap-cell writes and reads of the message payload, keyed by topic (an `os.Getenv("X")` topic is the symbol `${env:X}`); sarama `ConsumeClaim` callbacks get `Endpoint{MESSAGE}` |
| `--http-seed-request` | `false` | with `--http-routes`: also add the request parameters (`r`, `c`) of each [handler of HTTP requests](flow-ir.md#http-starts) to `source_params` of the CGF. Off by default: a whole request taints every `context.Context` that it gives out. The Flow IR has these entries without this flag |

### Exit codes

| code | when |
|---|---|
| 0 | success, including a run with no contracts when `--require-contracts` is not set, and a failed cgstore write |
| 1 | any other error: invalid flag value, `--mode mr` without `--base`/`--head`, no `go.mod` in the directory or its parents, a `--scope` that matches no package, load failure or a load guard (toolchain skew, most packages failing to type-check, missing scope package), write failure, `git diff` failure |
| 2 | usage error: unknown flag or command, missing or extra `<repo-dir>`, a Flow IR flag without `--flow-ir`, a wrong `--flow-ir-without`, a `--library-calls` or `--reads` file that cannot be read. The message ends with a hint to run `pc-fe build --help` |
| 3 | `--require-contracts` and no boundary was found. All output is written: the code `3` says that the result has no entry and no call to another service, so a tool that reads it finds nothing. A caller that wants the output can treat `3` as success with a warning |

Errors are printed once to stderr as `error: <message>`.

### Environment

`pc-fe` reads no environment variables itself. `go/packages` runs the `go`
command, so `GOFLAGS`, `GOTOOLCHAIN`, `GOWORK`, `GOPROXY`, `CGO_ENABLED` and
the other Go variables apply as they would to `go build`. `git` is run, when
available, for `rev-parse`, `status` (cgstore) and `diff` (`mr` mode).

## pc-fe flowir-dump

```text
pc-fe flowir-dump [flags] <file-or-dir>...
```

A tool for work on the frontend and on rules: it prints Flow IR files. For a
directory it prints each `*.pb` file in it. The default is a text form, one
function after the other, the same for the same input.

| flag | default | meaning |
|---|---|---|
| `--json` | `false` | print JSON |
| `--facts` | `false` | print how often each kind of fact occurs, summed over the files |
| `--sizes` | `false` | print the size in bytes of each part of the files, summed over the files |

`scripts/flowir-facts.sh <dir>` prints the same counts and marks the kinds that
do not occur.

## cgfdump

```text
cgfdump [-flow <substring>] <file.pb>
cgfdump -sites <file.pb | dir>
cgfdump -contracts <file.pb | dir>
```

Decodes one CGF file and prints each function and its call sites:

```text
FN (*example.com/backend/app.Implementation).GetAccount iid=6fc27fbafc52 src_params=[1] binds=1 at=app/app.go:19
  cs=0 kind=STATIC callee=(*example.com/backend/store.Storage).FindAccountByNumber n=1 opaque=false conf=1.0000 argc=2 iids=[ 1f166ff79d11]
```

`iid` is truncated to 12 hex digits, `src_params` are the untrusted
parameter indices, `binds` counts the contracts the function implements and
`at` is the function's source position. A
synthetic HTTP client site ends in `http="<METHOD>" <path>`.

| flag | default | meaning |
|---|---|---|
| `-flow` | empty | also print flow vertices and edges for functions whose name contains the substring |
| `-sites` | `false` | one tab-separated row per call site instead: function, call-site id, opaque, confidence, comma-separated full callee iids. Accepts a directory |
| `-contracts` | `false` | the package's contract facts instead: one `ENDPOINT`, `GRPC`, `GRAPHQL` or `HTTP` line each, the HTTP line with method, canonical path, display path, framework, request parameters and handler. Accepts a directory |

```text
HTTP POST /api/users display=/api/users framework=net/http request_params=[1] handler=(*example.com/httpapi/stdapi.Server).createUser
```

`-version` prints the version. `-h` or `--help` prints the usage and exits 0.
Exit codes: 0 on success, 2 on a bad flag, with no file argument, or on an
unreadable or undecodable file (the latter reported as a Go panic).

## cgfstat

```text
cgfstat <cgf-dir> [<cgf-dir>...]
```

Prints call-site statistics per directory:

```text
out/cgf/backend: shards=3 fns=23 sites=19 opaque=2
  fan-out (len CalleeIids → sites):
      1 → 19
  dispatch_confidence → sites:
    1.0000 → 19
```

`-version` prints the version and `-h` or `--help` the usage. Exit codes: 0
on success, 1 on an unreadable or undecodable file,
2 with no arguments. A directory with no `.pb` files (or one that does not
exist) prints zero counts and exits 0.

## Scripts

The development scripts in `scripts/` are described in
[CONTRIBUTING.md](../CONTRIBUTING.md).
