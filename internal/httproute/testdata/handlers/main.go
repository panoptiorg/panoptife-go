// Package main gives handlers to an HTTP server in ways that hide them from a
// search for registrations, next to functions that only look like handlers.
package main

import (
	"net/http"
	"os"
)

func inTable(w http.ResponseWriter, r *http.Request)       {}
func inMap(w http.ResponseWriter, r *http.Request)         {}
func byHelper(w http.ResponseWriter, r *http.Request)      {}
func atUnknownPath(w http.ResponseWriter, r *http.Request) {}

func wrapped(w http.ResponseWriter, r *http.Request) error { return nil }

func withUser(w http.ResponseWriter, r *http.Request, user string) {}

type api interface {
	Create(w http.ResponseWriter, r *http.Request)
}

type server struct{}

func (s *server) Create(w http.ResponseWriter, r *http.Request) {}
func (s *server) Delete(w http.ResponseWriter, r *http.Request) {}

type app struct{}

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) { onlyCalled(w, r) }

// withError is a type of functions that has the method ServeHTTP itself.
type withError func(w http.ResponseWriter, r *http.Request) error

func (h withError) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h(w, r); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func converted(w http.ResponseWriter, r *http.Request) error { return nil }

type list[T any] struct{ items []T }

func (l *list[T]) ServeHTTP(w http.ResponseWriter, r *http.Request) {}

type page struct{ *list[string] }

// decode has two instances. Its generic body never runs.
func decode[T any](f func(T)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in T
		f(in)
	}
}

// No handlers: nothing uses unused, app calls onlyCalled with its own request,
// and sign changes a request that this program sends.
func unused(w http.ResponseWriter, r *http.Request)     {}
func onlyCalled(w http.ResponseWriter, r *http.Request) {}
func sign(r *http.Request) error                        { return nil }

func wrap(f func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := f(w, r); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}
}

func auth(f func(http.ResponseWriter, *http.Request, string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f(w, r, r.Header.Get("User")) })
}

func register(mux *http.ServeMux, path string, h http.HandlerFunc) { mux.HandleFunc(path, h) }

func send(edit func(*http.Request) error) error {
	r, err := http.NewRequest(http.MethodGet, "http://example.com", nil)
	if err != nil {
		return err
	}
	return edit(r)
}

var table = []struct {
	path string
	h    http.HandlerFunc
}{{"/table", inTable}}

func routes(a api, s *server) *http.ServeMux {
	mux := http.NewServeMux()
	for _, row := range table {
		mux.HandleFunc(row.path, row.h)
	}
	for path, h := range map[string]func(http.ResponseWriter, *http.Request){"/map": inMap} {
		mux.HandleFunc(path, h)
	}
	register(mux, "/helper", byHelper)
	mux.HandleFunc(os.Getenv("STATUS_PATH"), atUnknownPath)
	mux.HandleFunc("/wrapped", wrap(wrapped))
	mux.Handle("/user", auth(withUser))
	mux.HandleFunc("/interface", a.Create)
	mux.HandleFunc("/method", s.Delete)
	mux.Handle("/converted", withError(converted))
	mux.Handle("/numbers", &list[int]{})
	mux.Handle("/page", page{&list[string]{}})
	mux.Handle("/decode/int", decode(func(int) {}))
	mux.Handle("/decode/string", decode(func(string) {}))
	return mux
}

func main() {
	if err := send(sign); err != nil {
		panic(err)
	}
	go func() { panic(http.ListenAndServe(":8081", &app{})) }()
	panic(http.ListenAndServe(":8080", routes(&server{}, &server{})))
}
