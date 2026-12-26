package main

import (
	"context"

	"example.com/streams/pb"
	"google.golang.org/grpc"
)

type notes = grpc.BidiStreamingClient[pb.Note, pb.Note]

func inGoroutine(ctx context.Context, c pb.RoomClient, n *pb.Note) {
	s, err := c.Enter(ctx)
	if err != nil {
		return
	}
	done := make(chan bool)
	go func() {
		_, _ = s.Recv()
		close(done)
	}()
	_ = s.Send(n)
	<-done
}

func inClosure(ctx context.Context, c pb.RoomClient, n *pb.Note) {
	s, _ := c.Leave(ctx)
	done := make(chan error)
	go func() { done <- s.Send(n) }()
	<-done
}

func again(ctx context.Context, c pb.RoomClient, n *pb.Note) {
	s, err := c.Enter(ctx)
	if err != nil {
		s, _ = c.Enter(ctx)
	}
	_ = s.Send(n)
}

func inLoop(ctx context.Context, c pb.RoomClient, n *pb.Note) {
	var s notes
	for range 3 {
		if o, err := c.Leave(ctx); err == nil {
			s = o
		}
	}
	defer func() { _ = s.CloseSend() }()
	_ = s.Send(n)
}

// either sends into the stream of one of two methods.
func either(ctx context.Context, c pb.RoomClient, n *pb.Note, leave bool) {
	s, _ := c.Enter(ctx)
	if leave {
		s, _ = c.Leave(ctx)
	}
	_ = s.Send(n)
}

type holder struct{ s notes }

func inField(ctx context.Context, c pb.RoomClient, n *pb.Note) {
	s, _ := c.Enter(ctx)
	h := &holder{s: s}
	h.put(n)
}

func (h *holder) put(n *pb.Note) { _ = h.s.Send(n) }

func open(ctx context.Context, c pb.RoomClient) (notes, error) { return c.Leave(ctx) }

func fromHelper(ctx context.Context, c pb.RoomClient, n *pb.Note) {
	s, err := open(ctx, c)
	if err == nil {
		_ = s.Send(n)
	}
}

func anyMessage(ctx context.Context, c pb.RoomClient, n *pb.Note) {
	s, _ := c.Enter(ctx)
	_ = s.SendMsg(n)
}

// noter has only what the function put needs of a stream.
type noter interface{ Send(*pb.Note) error }

func toNoter(ctx context.Context, c pb.RoomClient, n *pb.Note) {
	s, _ := c.Enter(ctx)
	put(s, n)
}

func put(to noter, n *pb.Note) { _ = to.Send(n) }

func asValue(ctx context.Context, c pb.RoomClient, n *pb.Note) {
	s, _ := c.Leave(ctx)
	with(n, s.Send)
}

func with(n *pb.Note, do func(*pb.Note) error) { _ = do(n) }

// named has all its methods from the stream in it.
type named struct {
	notes
	name string
}

func inWrapper(ctx context.Context, c pb.RoomClient, n *pb.Note) {
	s, _ := c.Leave(ctx)
	exchange(&named{s, "a"}, n)
}

func exchange(s notes, n *pb.Note) (*pb.Note, error) {
	if err := s.Send(n); err != nil {
		return nil, err
	}
	return s.Recv()
}
