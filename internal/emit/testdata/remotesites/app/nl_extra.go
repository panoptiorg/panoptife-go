//go:build extra

package app

import _ "unsafe"

//go:linkname newNlMock example.com/remotesites/pb/nl.newNlMock
func newNlMock() any

func init() { NlHook = newNlMock }
