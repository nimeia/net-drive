package main

import (
	"flag"
	"fmt"
	"log"
	"net"

	"developer-mount/internal/schedule"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:17900", "listen address")
	flag.Parse()

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("devmount-schedule listening on %s\n", ln.Addr().String())

	svc := schedule.NewService()
	svc.OnRegister(func(workspaceID, state string) {
		fmt.Printf("{\"ok\":true,\"workspaceId\":%q,\"state\":%q}\n", workspaceID, state)
	})
	if err := svc.Serve(ln); err != nil {
		log.Fatal(err)
	}
}
