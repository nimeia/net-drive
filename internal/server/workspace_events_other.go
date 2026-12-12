//go:build !windows

package server

func workspaceEvents(_ string, _ <-chan struct{}) <-chan []string { return nil }
