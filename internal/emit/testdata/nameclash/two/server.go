package two

import (
	"context"

	"example.com/nameclash/two/pb"
)

type server struct{ pb.UnimplementedClashServer }

// Handle is the handler of this package.
func (s *server) Handle(ctx context.Context, req *pb.ClashRequest) (*pb.ClashResponse, error) {
	_ = req.Name
	return &pb.ClashResponse{}, nil
}
