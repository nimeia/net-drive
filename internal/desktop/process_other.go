//go:build !windows

package desktop

import (
	"fmt"
	"os/exec"
)

func configureBackgroundCommand(_ *exec.Cmd) {}

func openWorkspacePath(path string) error {
	return fmt.Errorf("opening %q is only supported on Windows", path)
}

func applyLaunchAtLogin(bool) error {
	return nil
}
