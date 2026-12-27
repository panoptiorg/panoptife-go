package extra

import (
	"fmt"

	"example.com/cdscope/lib"
)

type sink struct{}

func (sink) Put(s string) { fmt.Println(s) }

func init() { lib.Reg = sink{} }
