//go:build extra

// Command extra is built only with the extra tag; it uses the mock.
package main

import "example.com/remotesites/pb/to"

func main() { _ = to.TagOnlyMockClient(&to.MockTagOnlyMockClient{}) }
