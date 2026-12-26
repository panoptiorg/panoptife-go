//go:build extra

package app

import "example.com/remotesites/pb/tg"

// FakeTag gives the mock of TagMockClient in a build with the extra tag.
func FakeTag() tg.TagMockClient { return &tg.MockTagMockClient{} }
