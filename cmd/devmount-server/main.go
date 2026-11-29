package main

import (
	"developer-mount/internal/server"
	"flag"
	"log"
	"net/http"
	"os"
	"time"
)

func main() {
	configPath := flag.String("config", "", "optional server config JSON path")
	addr := flag.String("addr", "", "listen address override")
	root := flag.String("root", "", "root directory override")
	statusAddr := flag.String("status-addr", "", "optional status HTTP listen address")
	authToken := flag.String("auth-token", os.Getenv("DEVMOUNT_AUTH_TOKEN"), "authentication token override (or set DEVMOUNT_AUTH_TOKEN)")
	auditLog := flag.String("audit-log", "", "audit log path override")
	tlsCert := flag.String("tls-cert", "", "TLS certificate file override")
	tlsKey := flag.String("tls-key", "", "TLS private key file override")
	flag.Parse()
	srv := server.New("127.0.0.1:17890")
	cfg := server.ServerConfig{}
	if *configPath != "" {
		loaded, err := server.LoadServerConfig(*configPath)
		if err != nil {
			log.Fatal(err)
		}
		cfg = loaded
		if err := cfg.ApplyToServer(srv); err != nil {
			log.Fatal(err)
		}
	}
	if *addr != "" {
		srv.Addr = *addr
	}
	if *root != "" {
		srv.RootPath = *root
	}
	if *authToken != "" {
		srv.AuthToken = *authToken
	}
	if *auditLog != "" {
		if srv.Audit != nil {
			_ = srv.Audit.Close()
		}
		audit, err := server.NewAuditLogger(*auditLog)
		if err != nil {
			log.Fatal(err)
		}
		srv.Audit = audit
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		log.Fatal("-tls-cert and -tls-key must be configured together")
	}
	if *tlsCert != "" {
		tlsConfig, err := server.LoadServerTLSConfig(*tlsCert, *tlsKey)
		if err != nil {
			log.Fatal(err)
		}
		srv.TLSConfig = tlsConfig
	}
	if srv.AuthToken == "" {
		log.Fatal("authentication token is required; use -auth-token, auth_token_env, or DEVMOUNT_AUTH_TOKEN")
	}
	if srv.Audit != nil {
		defer srv.Audit.Close()
	}
	listenStatus := *statusAddr
	if listenStatus == "" {
		listenStatus = cfg.StatusAddr
	}
	if listenStatus != "" {
		if err := server.ValidateStatusAddress(listenStatus); err != nil {
			log.Fatal(err)
		}
		go func() {
			log.Printf("devmount status server listening on %s", listenStatus)
			statusServer := &http.Server{
				Addr:              listenStatus,
				Handler:           server.NewStatusHandler(srv),
				ReadHeaderTimeout: 5 * time.Second,
				ReadTimeout:       10 * time.Second,
				WriteTimeout:      10 * time.Second,
				IdleTimeout:       60 * time.Second,
				MaxHeaderBytes:    16 * 1024,
			}
			if err := statusServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("status server exited: %v", err)
			}
		}()
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
