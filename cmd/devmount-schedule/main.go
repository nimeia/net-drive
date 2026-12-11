package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"time"

	"developer-mount/internal/schedule"
	"developer-mount/internal/scheduletui"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:17900", "listen address")
	view := flag.String("view", "auto", "auto, tui, or log")
	flag.Parse()

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	svc := schedule.NewService()
	useTUI, err := scheduletui.Select(*view, scheduletui.IsTerminal(os.Stdin) && scheduletui.IsTerminal(os.Stdout))
	if err != nil {
		_ = ln.Close()
		log.Fatal(err)
	}
	if useTUI {
		errCh := make(chan error, 1)
		go func() {
			errCh <- svc.Serve(ln)
		}()
		runErr := scheduletui.Run(os.Stdin, os.Stdout, scheduletui.Options{
			Addr:     ln.Addr().String(),
			Started:  time.Now(),
			Snapshot: svc.Snapshot,
		})
		_ = ln.Close()
		if serveErr := <-errCh; serveErr != nil && runErr == nil {
			runErr = serveErr
		}
		if runErr != nil {
			log.Fatal(runErr)
		}
		return
	}

	fmt.Printf("devmount-schedule listening on %s\n", ln.Addr().String())
	svc.OnRegister(func(workspaceID, state string) {
		fmt.Printf("{\"ok\":true,\"workspaceId\":%q,\"state\":%q}\n", workspaceID, state)
	})
	if err := svc.Serve(ln); err != nil {
		log.Fatal(err)
	}
}
