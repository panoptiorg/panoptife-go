# Flow IR

`pc-fe build --flow-ir <dir>` writes the Flow IR, one file for each CGF package
file, with the same name. It is the input of `panopticode scan`. The messages
are in [proto/flowir.proto](../proto/flowir.proto). `pc-fe flowir-dump <dir>`
prints the files ([cli.md](cli.md#pc-fe-flowir-dump)).

The Flow IR states what the code does. It has no rules of its own: the engine
decides what each fact means for a route. The CGF is the same, byte for byte,
with and without the Flow IR.

## What it says more than CGF

CGF says which values of a function can flow into which. The Flow IR keeps the
steps of the function themselves:

- **Fields, with their identity and at any depth.** `log(req.User.Address.City)`
  reads three named fields. A CGF field path stops at two.
- **Objects.** `a := &Job{}; a.Name = name` is a write into the object that `a`
  points to. A read of `Name` from another object does not get `name`.
- **Constant tests.** In `if kind == "public" { log(kind) }` the value in the
  branch is known to be `"public"`. The same is true for a key of a map
  (`if !allowed[kind] { return }`) and for an element of a list
  (`slices.Contains(kinds, kind)`), when the program never changes the map or
  the list. It can be a package variable.
- **Paths that stay in a folder.** `filepath.Clean("/" + name)` has no `..`. The
  result has a mark of its own when the program puts it only behind another
  path, as in `filepath.Join(folder, filepath.Clean("/"+name))`.
- **Each entry from outside.** Every method of a gRPC server is an entry through
  its messages, also when their package is not one of `--pb-paths`. A type is a
  server when it has all methods of the generated interface, also from a base
  struct, and the program uses it as a server: it embeds a type of the generated
  code, or the program converts it to the generated interface or registers a
  server without saying its type. A message without fields brings no data and is
  not listed.
- **The full name of a gRPC method.** An entry and a call of another service both
  have the name on the wire, `/shop.orders.v1.OrdersService/ListOrders`, when the
  generated code says it. So two services of the same Go package name stay apart.
- **The fields of messages.** A package states the fields of each message that its
  gRPC methods, and its calls of other services, take or give, up to three
  messages deep. The generated code can be in another module, and a gateway hands
  a message on without a word about its fields. So the engine still knows which
  field goes where.
- **gRPC streams.** `Send` and `Recv` are steps on the stream object, which has
  one part for the messages that come in and one for those that go out. So a
  message can go through helpers, structs and goroutines between the stream and
  the code that uses it, also through a smaller interface of the program, a
  method value such as `stream.Send`, and a type with the stream in an embedded
  field. A `Send` names the method whose call opened the stream. This works for
  the generic stream types of `google.golang.org/grpc` and for the older
  generated ones.
- **Interfaces.** For each type of the program, the interfaces of libraries
  that it satisfies, so that a rule on `io.Writer` finds your writer.
- **Targets in the standard library.** An interface call that can reach a
  function of the standard library names it: `db.QueryRowContext` through your
  own interface is `(*database/sql.DB).QueryRowContext` when a `*sql.DB` gets
  into the interface. The CGF does not name these targets.
- **Generated protobuf getters** of dependency packages have their bodies, also
  those of the older generators.

## Parts

Each part below is on with `--flow-ir`. `--flow-ir-without <name>` switches one
off, for work on the frontend.

### step-order

The blocks of each function, and the place of each call between the other
steps. With it the engine knows which object a field held at a write:

```go
box.value = secret
log(box.value) // the field holds secret here
box.value = "-"
```

### checks

What the branches of a function tell. Needs `step-order`.

```go
if _, err := uuid.Parse(id); err != nil {
	return err
}
log(id) // id passed the check: Parse gave no error
```

A check marks a route. It does not remove it.

### characters

One byte or rune of a text counts as text, not as a number. So a text that a
function builds from characters stays a text:

```go
for _, r := range name {
	b.WriteRune(r) // the result holds the name
}
```

### closed-dispatch

At an interface call, the targets are every function that the call can reach in
the binaries of this repository: the main packages and all packages that they
import. The CGF keeps one more entry for an unknown target. The Flow IR does
not.

```go
var s Store = newSQLStore() // the only Store that the program has
s.Save(user)                // one target, and no unknown one
```

A call stays open when the program is not whole: no main package, a plugin, a
type made from `unsafe.Pointer`, a generic type with the method, and so on.
`--never-build-tags` and `--extra-build-tags` say which builds exist.

### remote-sites

Marks a call that goes to another service and runs no code of this program.
Needs `closed-dispatch`.

```go
resp, err := accounts.GetAccount(ctx, req) // a generated gRPC client only
```

A call that can also reach code of the program (a cache, a wrapper) is not
marked.

### requests

The contract of a call to another service, and the parts of the request on both
sides: HTTP with `net/http`, GraphQL resolvers of gqlgen, and Kafka with
kafka-go, sarama and franz-go.

```go
body, _ := json.Marshal(NewNote{Text: text})
http.Post("http://notes/users/"+id, "application/json", bytes.NewReader(body))
// contract http:POST /users/{}: id is in the path, NewNote is the body
```

A Kafka writer can also come from another function, when all writers of the
program have one topic. The contract of an HTTP request is at the call that sends
it. When no call is known to send it, the contract is at `http.NewRequest`.

A function of the program can send the request for its callers. Then the call has
one more site with the name `<request>:` and the function, because only the caller
knows the method and the path:

```go
client.do(ctx, "POST", "/users", user, &made)
// contract http:POST /users: user is the body, and made gets the answer
```

This works through at most five functions, and not for a function that sends more
than six requests. The address can also stand in a field of a struct, when the
program sets this field to one text only. When the field gets the text from the
environment, the host is only a name: `{ORDERS_URL}`.

When the function decodes the answer into a variable and does nothing else with
the text, the type of the variable has the names in the answer.

### closed-sources

The parts of GraphQL resolver arguments that can hold only a constant of an
enum, because the generated unmarshalers reject all other values.

```graphql
input Filter { status: Status, query: String }
```

Here `filter.status` is closed and `filter.query` is not.

### http-starts

Each handler of HTTP requests is an entry from outside through its request
parameters. In CGF this needs `--http-seed-request`.

A handler is a function that the code uses as a value, and that takes a request
together with the writer of its answer: `http.ResponseWriter` and
`*http.Request`, `*gin.Context`, or `echo.Context`. It can have more parameters
and any results. The `ServeHTTP` method of a type is a handler too, when the
code uses the type as an `http.Handler`: a struct, a function type or an
instance of a generic type. Of a generic function, each instance that the code
uses is a handler.

The entry does not need a route, so the code can hide the registration:

```go
mux.HandleFunc("GET /users/{id}", getUser) // getUser is an entry through r
for _, row := range table {
	mux.HandleFunc(row.path, row.handler) // so is each function in the table
}
mux.Handle("POST /orders", wrap(createOrder)) // createOrder, and the closure of wrap
```

A handler that the code keeps and never registers is an entry too. A function
with a request and without a writer is none, because a client uses such
functions to prepare its requests.

### interceptors

Each gRPC server interceptor that a main package installs is an entry, because
it gets the message of each request.

```go
grpc.NewServer(grpc.UnaryInterceptor(logRequests))
```

### format-verbs

At a printf-like call with a constant format, an argument that only `%T` or
`%p` prints gives its type name or its address, not its content. Wrappers
around `fmt` are found too.

```go
log.Printf("bad request type %T", req) // no field of req is in the text
```

### unused-args

The arguments that a function of a dependency never reads.

```go
func New(ctx context.Context, name string) *Client { return &Client{name: name} }
// ctx is never read: a call with a secret in ctx does not put it in the result
```

### caller-copies

One more record of a function for the callers whose arguments switch off a part
of it: a constant, a new object with only some fields set, or the type behind
an interface value.

```go
func save(u User, debug bool) {
	if debug {
		log(u)
	}
}

save(u, false) // this call does not reach the log
```

### key-copies

Also one record for each constant map key that callers give. Needs
`caller-copies`.

```go
func get(m map[string]string, k string) string { return m[k] }

get(values, "user") // gives the "user" entry only
```

### panic-values

The way of a value from a `panic` to the `recover` that gets it. Needs
`caller-copies`.

```go
func check(r *Request) { panic(r.Name) }

defer func() { log(recover()) }()
check(req) // the name reaches the log
```

### function-values

A small record for each library function that the program uses as a value, and
a call of a package variable that always holds one function is a call of this
function.

```go
apply(strings.ToLower, name) // the call in apply reaches strings.ToLower
```

A call through a function variable of a library whose code is not here has the
name of the variable, so a rule can describe it. When the program puts an own
function into the variable, the call is a call of this function.

```go
render.Decode(r, &in) // github.com/go-chi/render.Decode is a variable
```

### map-key-tests

Membership tests on maps whose keys are all made from constants, but are not
all constant expressions.

```go
var allowed = map[string]bool{strings.ToLower("A"): true}

if _, ok := allowed[kind]; ok {
	log(kind) // kind is one of the keys
}
```

### text-free-types

The types whose values can hold no text, for example `int`, `bool`, or a struct
of numbers.

### library-calls

Library functions that call a method of an argument. A list is built into
`pc-fe`; `--library-calls <file>` adds your own lines:

```text
# function               the call that it makes
calls fmt.Fprintf        $0.Write(fmt.Sprintf($1, $2))
wraps bufio.NewWriter    0
later (*bufio.Writer).Write  $0.Write($1)
```

`calls` is a call that happens now. `later` is a call that can also happen
later (a buffer). `wraps <function> <n>` says that the result writes to the
operand `n`. `$0` is the first operand: the receiver, when the function has
one. A line counts only when the method is in the program.

### reads

Library packages and functions that only read what their arguments lead to:
they do not change it, and they give no pointer to it to other code. A list is
built into `pc-fe`; `--reads <file>` adds your own, one name on each line in
the form of `types.Func.FullName`. `#` starts a comment. Needs `caller-copies`.

```text
example.com/shop/validate
(*example.com/shop/audit.Writer).Record
```
