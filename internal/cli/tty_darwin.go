//go:build darwin

package cli

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func isTerminal(r io.Reader) bool {
	file, ok := r.(*os.File)
	if !ok {
		return false
	}
	if _, err := unix.IoctlGetTermios(int(file.Fd()), unix.TIOCGETA); err != nil {
		return false
	}
	return true
}
