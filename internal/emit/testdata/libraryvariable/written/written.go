// Package libvariable writes its own function into the variable of a library.
package libvariable

import "flag"

func Show() {
	flag.Usage = help
	flag.Usage()
}

func help() {}
