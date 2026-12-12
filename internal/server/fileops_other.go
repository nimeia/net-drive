//go:build !windows

package server

import "os"

func indexedChildNames(_ *os.File, _ []string) ([]string, bool) {
	return nil, false
}

func createNeedsCaseProbe(overwrite bool) bool {
	return true
}

func openFileShared(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag, perm)
}

func removeSameFile(path string, identity os.FileInfo) (bool, error) {
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(identity, current) {
		return false, err
	}
	err = os.Remove(path)
	return err == nil, err
}

func renamePathOS(src, dst string, replace bool) error {
	_ = replace
	return os.Rename(src, dst)
}
