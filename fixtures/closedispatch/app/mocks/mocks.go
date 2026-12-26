// Package mocks is imported by no main package.
package mocks

type FakeSub struct{}

func (FakeSub) BuildWhere(s string) string { return s }
