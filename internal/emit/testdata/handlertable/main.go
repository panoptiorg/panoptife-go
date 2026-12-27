// Package main has HTTP handlers, and no registration names one of them.
package main

import "net/http"

func show(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(r.FormValue("name"))) }

func main() {
	mux := http.NewServeMux()
	for path, h := range map[string]http.HandlerFunc{"/show": show} {
		mux.HandleFunc(path, h)
	}
	panic(http.ListenAndServe(":8080", mux))
}
