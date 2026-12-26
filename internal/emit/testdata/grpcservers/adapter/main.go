// The only type with the method of the service calls the service.
package main

import (
	"context"

	"example.com/servers/log"
)

type client struct{ to log.LogClient }

func (c client) Add(ctx context.Context, l *log.Line) (*log.Line, error) { return c.to.Add(ctx, l) }

func main() { _, _ = client{}.Add(context.Background(), &log.Line{Text: "fixed"}) }
