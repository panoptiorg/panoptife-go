package main

import (
	"context"

	"example.com/streams/old"
	"example.com/streams/pb"
	"google.golang.org/grpc"
)

// base has methods of the service, and server has them from it.
type base struct{ pb.UnimplementedChatServer }

func (base) Get(ctx context.Context, m *pb.Message) (*pb.Reply, error) {
	return &pb.Reply{Text: m.Text}, nil
}

type server struct {
	base
	last string
}

func (s *server) Talk(stream grpc.BidiStreamingServer[pb.Message, pb.Reply]) error {
	m, err := stream.Recv()
	if err != nil {
		return err
	}
	s.last = m.Text
	return stream.Send(&pb.Reply{Text: s.last})
}

// journal serves a service of older generated code. No type of the generated
// code is in it.
type journal struct{}

func (journal) Read(l *old.Line, to old.Log_ReadServer) error { return to.Send(l) }

func (journal) GetLast(ctx context.Context, l *old.Line) (*old.Line, error) { return l, nil }

// reader has the name of one method only.
type reader struct{}

func (reader) Read(l *old.Line, to old.Log_ReadServer) error { return to.Send(l) }

// getter is what the program needs of the client.
type getter interface {
	GetLast(ctx context.Context, in *old.Line, opts ...grpc.CallOption) (*old.Line, error)
}

func call(ctx context.Context, c pb.ChatClient, l getter) (string, error) {
	watch, err := c.Watch(ctx, &pb.Message{})
	if err != nil {
		return "", err
	}
	one, err := watch.Recv()
	if err != nil {
		return "", err
	}
	if _, err := l.GetLast(ctx, &old.Line{Text: one.Text}); err != nil {
		return "", err
	}
	talk, err := c.Talk(ctx)
	if err != nil {
		return "", err
	}
	return "", say(talk)
}

func say(to grpc.BidiStreamingClient[pb.Message, pb.Reply]) error {
	return to.Send(&pb.Message{Text: "hello"})
}

// counted is a stream of the program, around another one.
type counted struct {
	grpc.BidiStreamingClient[pb.Message, pb.Reply]
	n int
}

func (c *counted) Send(m *pb.Message) error {
	c.n++
	return c.BidiStreamingClient.Send(m)
}

// logged is around the generated client. It has its own method Get, and the
// others from the client.
type logged struct {
	pb.ChatClient
	last string
}

func (l *logged) Get(ctx context.Context, m *pb.Message, opts ...grpc.CallOption) (*pb.Reply, error) {
	l.last = m.Text
	return l.ChatClient.Get(ctx, m, opts...)
}

func ask(ctx context.Context, c pb.ChatClient) (*pb.Reply, error) {
	return c.Get(ctx, &pb.Message{Text: "hello"})
}

func main() {
	_, _ = ask(context.Background(), &logged{})
	var servers []any
	servers = append(servers, &server{}, reader{})
	old.RegisterLogServer(nil, journal{})
	_, _ = call(context.Background(), nil, nil)
	_ = say(&counted{})
	_ = servers
}
