//go:build extra

package dt

// FakeDirTag gives the mock in a build with the extra tag.
func FakeDirTag() DirTagMockClient { return &MockDirTagMockClient{} }
