// Package runtime has the declarations of the gateway library that the test needs.
package runtime

import "context"

func AnnotateContext(ctx context.Context, method string) context.Context { return ctx }
