package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"developer-mount/internal/client"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:17890", "server address")
	token := flag.String("token", os.Getenv("DEVMOUNT_AUTH_TOKEN"), "authentication token (or set DEVMOUNT_AUTH_TOKEN)")
	tlsCA := flag.String("tls-ca", "", "optional PEM CA bundle for TLS")
	tlsServerName := flag.String("tls-server-name", "", "TLS server name override")
	tlsInsecure := flag.Bool("tls-insecure-skip-verify", false, "skip TLS certificate verification (development only)")
	flag.Parse()
	if *token == "" {
		log.Fatal("authentication token is required; use -token or DEVMOUNT_AUTH_TOKEN")
	}

	c := client.New(*addr)
	if *tlsCA != "" || *tlsServerName != "" || *tlsInsecure {
		tlsConfig, err := client.LoadTLSConfig(*tlsCA, *tlsServerName, *tlsInsecure)
		if err != nil {
			log.Fatal(err)
		}
		c.TLSConfig = tlsConfig
	}
	if err := c.Connect(); err != nil {
		log.Fatal(err)
	}
	defer c.Close()

	helloResp, err := c.Hello()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("hello: server=%s version=%s selected=%d\n", helloResp.ServerName, helloResp.ServerVersion, helloResp.SelectedProtocolVersion)

	authResp, err := c.Authenticate(*token)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("auth: principal=%s authenticated=%v\n", authResp.PrincipalID, authResp.Authenticated)

	sessionResp, err := c.CreateSession("client-1", 30)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("session: id=%d state=%s expires=%s\n", sessionResp.SessionID, sessionResp.State, sessionResp.ExpiresAt)

	hbResp, err := c.Heartbeat()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("heartbeat: state=%s expires=%s\n", hbResp.State, hbResp.ExpiresAt)

	rootAttr, err := c.GetAttr(c.RootNodeID)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("root: node=%d type=%s\n", rootAttr.Entry.NodeID, rootAttr.Entry.FileType)

	dirResp, err := c.OpenDir(c.RootNodeID)
	if err != nil {
		log.Fatal(err)
	}
	defer c.CloseDir(dirResp.DirCursorID)
	listResp, err := c.ReadDir(dirResp.DirCursorID, 0, 16)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := c.CloseDir(dirResp.DirCursorID); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("root entries (%d):\n", len(listResp.Entries))
	for _, entry := range listResp.Entries {
		fmt.Printf("- %s [%s]\n", entry.Name, entry.FileType)
	}
}
