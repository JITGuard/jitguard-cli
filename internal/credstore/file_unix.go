//go:build !windows

package credstore

import "os"

func isWindows() bool { return false }

func secureFile(path string) error {
	return os.Chmod(path, 0o600)
}

func secureDir(path string) error {
	return os.Chmod(path, 0o700)
}
