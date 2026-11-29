//go:build !windows

package server

import "os"

func createNeedsCaseProbe(overwrite bool) bool {
	return true
}

func openFileShared(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag, perm)
}

func renamePathOS(src, dst string, replace bool) error {
	_ = replace
	return os.Rename(src, dst)
}
