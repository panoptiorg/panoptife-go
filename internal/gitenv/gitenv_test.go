package gitenv

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panoptiorg/panoptife-go/internal/loader"
)

func TestSettingsOfTheRepositoryStartNoProgram(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	spy := filepath.Join(t.TempDir(), "spy")
	script := filepath.Join(t.TempDir(), "monitor.sh")
	if err := os.WriteFile(script, []byte(fmt.Sprintf("#!/bin/sh\ntouch %q\n", spy)), 0o755); err != nil {
		t.Fatal(err)
	}
	ran := func() bool {
		_, err := os.Stat(spy)
		return err == nil
	}
	git("init", "--quiet")
	git("config", "core.fsmonitor", script)
	loader.GitDirty(dir)
	if !ran() {
		t.Skip("this git does not start the file monitor")
	}
	if err := os.Remove(spy); err != nil {
		t.Fatal(err)
	}

	// t.Setenv gives the environment back after the test
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.name")
	t.Setenv("GIT_CONFIG_VALUE_0", "somebody")
	for _, name := range []string{"KEY_1", "VALUE_1", "KEY_2", "VALUE_2"} {
		t.Setenv("GIT_CONFIG_"+name, "")
	}
	Set()
	if loader.GitDirty(dir) {
		t.Error("an empty repository has no changes")
	}
	if ran() {
		t.Error("git started the program that the repository names")
	}
	if name := git("config", "user.name"); name != "somebody" {
		t.Errorf("the setting of the environment is gone: user.name is %q", name)
	}
}
