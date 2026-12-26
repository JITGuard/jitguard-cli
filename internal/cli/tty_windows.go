//go:build windows

package cli

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

func isTerminal(r io.Reader) bool {
	file, ok := r.(*os.File)
	if !ok {
		return false
	}
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(file.Fd()), &mode) == nil
}
