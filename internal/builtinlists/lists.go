// Package builtinlists holds what the frontend knows about libraries without a
// file from the user.
package builtinlists

import _ "embed"

// LibraryCalls names the calls that library functions make to methods of their
// arguments, in the form that flowir.ParseLibraryCalls reads.
//
//go:embed library-calls.txt
var LibraryCalls string

// Reads names the packages and functions of libraries that only read what
// their arguments lead to, one on each line.
//
//go:embed reads.txt
var Reads string
