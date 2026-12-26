// Package dep reads memory through reflect.NewAt, once with a type that
// reflect.TypeOf names and once with a type given at run time.
package dep

import (
	"reflect"
	"unsafe"
)

type W interface{ A() string }

// AsW reads the memory at p as a W value.
func AsW(p unsafe.Pointer) W {
	return *reflect.NewAt(reflect.TypeOf((*W)(nil)).Elem(), p).Interface().(*W)
}

// At gives a value of type t over the memory at p.
func At(t reflect.Type, p unsafe.Pointer) reflect.Value { return reflect.NewAt(t, p).Elem() }
