package main

import (
	"os"

	"developer-mount/internal/climount"
	"developer-mount/internal/winclientlog"
)

func main() {
	logPath, _ := winclientlog.DefaultPath()
	os.Exit(climount.Run(os.Args[1:], climount.Options{
		StatusPath: climount.DefaultStatusPath(),
		LogPath:    logPath,
	}))
}
