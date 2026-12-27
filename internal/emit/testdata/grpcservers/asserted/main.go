// The type server says that it is a server.
package main

import (
	"context"

	"example.com/servers/log"
)

var _ log.LogServer = (*server)(nil)

type server struct{ last string }

func (s *server) Add(ctx context.Context, l *log.Line) (*log.Line, error) {
	s.last = l.Text
	return l, nil
}

// client has the same method, and calls the service for the program.
type client struct{ to log.LogClient }

func (c client) Add(ctx context.Context, l *log.Line) (*log.Line, error) { return c.to.Add(ctx, l) }

func main() {
	_, _ = (&server{}).Add(context.Background(), &log.Line{})
	_, _ = client{}.Add(context.Background(), &log.Line{})
}
