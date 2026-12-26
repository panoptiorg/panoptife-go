package app

import _ "unsafe"

// newMainMock is given by a function of a main package.
//
//go:linkname newMainMock main.newMainMock
func newMainMock() any

// MainHook gives what newMainMock gives.
func MainHook() any { return newMainMock() }
