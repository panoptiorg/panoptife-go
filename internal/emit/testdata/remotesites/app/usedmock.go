package app

import "example.com/remotesites/pb"

// Fake gives the mock of UsedMockClient: the program can build it.
func Fake() pb.UsedMockClient { return &pb.MockUsedMockClient{} }
