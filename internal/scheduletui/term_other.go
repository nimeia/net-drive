//go:build !windows

package scheduletui

import (
	"errors"
	"os"
)

// IsTerminal reports whether f is a console. This build has no console support.
func IsTerminal(*os.File) bool { return false }

func enterConsole(in, out *os.File) (func(), error) {
	return nil, errors.New("tui requires windows")
}

func consoleSize(*os.File) (int, int) { return 0, 0 }
