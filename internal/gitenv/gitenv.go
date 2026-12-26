// Package gitenv makes the git commands of this process safe for a repository that comes from somebody else.
package gitenv

import (
	"fmt"
	"os"
	"strconv"
)

// Set turns off the file monitor and the hooks for each git that this process starts, directly or through the go
// command: the settings of a repository can name any program for them. Settings that are in the environment already
// stay. Git reads these variables since version 2.31.
func Set() {
	n, err := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	if err != nil || n < 0 {
		n = 0
	}
	for _, setting := range [][2]string{{"core.fsmonitor", "false"}, {"core.hooksPath", os.DevNull}} {
		os.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", n), setting[0])
		os.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", n), setting[1])
		n++
	}
	os.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(n))
}
