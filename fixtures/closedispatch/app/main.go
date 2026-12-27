package main

import (
	"fmt"
	"os"

	"example.com/cdapp/lib"
)

func main() {
	fmt.Println(lib.Empty(os.Args[1], os.Args[2]), lib.Closed(os.Args[1]), lib.Opened(os.Args[1], len(os.Args) > 3),
		lib.Generic(os.Args[1]), lib.Embedded(os.Args[1]), lib.Unseen(os.Args[1]))
}
