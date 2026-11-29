//go:build !windows

package main

import "log"

func showFatalError(err error) {
	log.Printf("Developer Mount failed to start: %v", err)
}
