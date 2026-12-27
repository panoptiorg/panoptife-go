// Package pb has the form of the generated code of a service.
package pb

import (
	"context"

	"google.golang.org/grpc"
)

type Message struct{ Text string }

type Reply struct{ Text string }

type Note struct{ Text string }

const (
	Chat_Get_FullMethodName   = "/acme.chat.v1.Chat/Get"
	Chat_Watch_FullMethodName = "/acme.chat.v1.Chat/Watch"
	Chat_Talk_FullMethodName  = "/acme.chat.v1.Chat/Talk"
	Room_Enter_FullMethodName = "/acme.chat.v1.Room/Enter"
	Room_Leave_FullMethodName = "/acme.chat.v1.Room/Leave"
)

// RoomClient has two methods with the same messages.
type RoomClient interface {
	Enter(ctx context.Context, opts ...grpc.CallOption) (grpc.BidiStreamingClient[Note, Note], error)
	Leave(ctx context.Context, opts ...grpc.CallOption) (grpc.BidiStreamingClient[Note, Note], error)
}

func RegisterChatServer(s grpc.ServiceRegistrar, srv ChatServer) { s.RegisterService(nil, srv) }

type ChatClient interface {
	Get(ctx context.Context, in *Message, opts ...grpc.CallOption) (*Reply, error)
	Watch(ctx context.Context, in *Message, opts ...grpc.CallOption) (grpc.ServerStreamingClient[Reply], error)
	Talk(ctx context.Context, opts ...grpc.CallOption) (grpc.BidiStreamingClient[Message, Reply], error)
}

type ChatServer interface {
	Get(context.Context, *Message) (*Reply, error)
	Watch(*Message, grpc.ServerStreamingServer[Reply]) error
	Talk(grpc.BidiStreamingServer[Message, Reply]) error
	mustEmbedUnimplementedChatServer()
}

type UnimplementedChatServer struct{}

func (UnimplementedChatServer) Get(context.Context, *Message) (*Reply, error) { return nil, nil }
func (UnimplementedChatServer) Watch(*Message, grpc.ServerStreamingServer[Reply]) error {
	return nil
}
func (UnimplementedChatServer) Talk(grpc.BidiStreamingServer[Message, Reply]) error { return nil }
func (UnimplementedChatServer) mustEmbedUnimplementedChatServer()                   {}
