package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"developer-mount/internal/schedule"
	"developer-mount/internal/server"
	"developer-mount/internal/servertui"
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
	scheduleAddr := flag.String("schedule-addr", "", "scheduling service address")
	workspaceID := flag.String("workspace-id", "", "workspace id registered with the scheduling service")
	relayCredential := flag.String("relay-credential", "", "relay registration credential; must differ from the mount token")
	view := flag.String("view", "auto", "auto, tui, or log")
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
	useTUI, err := servertui.Select(*view, servertui.IsTerminal(os.Stdin) && servertui.IsTerminal(os.Stdout))
	if err != nil {
		log.Fatal(err)
	}
	var consoleLog *servertui.Log
	if useTUI {
		consoleLog = servertui.NewLog()
		log.SetOutput(consoleLog)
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
	if *scheduleAddr != "" || *workspaceID != "" || *relayCredential != "" {
		if *scheduleAddr == "" || *workspaceID == "" || *relayCredential == "" {
			log.Fatal("-schedule-addr, -workspace-id, and -relay-credential must be set together")
		}
		if *relayCredential == srv.AuthToken {
			log.Fatal("relay credential must not equal the mount token")
		}
		sched := *scheduleAddr
		id := *workspaceID
		cred := *relayCredential
		srv.OnServe = func(addr string) {
			go func() {
				for {
					endpoint, err := schedule.ServeWorkspace(context.Background(), schedule.JoinConfig{
						SchedAddr:   sched,
						WorkspaceID: id,
						Credential:  cred,
						BridgeAddr:  addr,
					})
					if err != nil {
						log.Printf("workspace registration failed: %v", err)
						time.Sleep(time.Second)
						continue
					}
					log.Printf("workspace %s registered with %s", id, sched)
					<-endpoint.Done()
					log.Printf("workspace registration ended")
					time.Sleep(time.Second)
				}
			}()
		}
	}
	if useTUI {
		errCh := make(chan error, 1)
		var serveFailure atomic.Value
		go func() {
			serveErr := srv.ListenAndServe()
			if serveErr != nil {
				serveFailure.Store(serveErr.Error())
			}
			errCh <- serveErr
		}()
		runErr := servertui.Run(os.Stdin, os.Stdout, servertui.Options{
			Snapshot: func() servertui.Data {
				now := time.Now()
				health, _ := srv.SnapshotHealth()
				data := servertui.Data{
					Status:       srv.SnapshotStatus(now),
					Health:       health,
					Runtime:      srv.SnapshotRuntime(now),
					Sessions:     srv.SessionManager.List(now),
					Logs:         consoleLog.Lines(),
					TLS:          srv.TLSConfig != nil,
					ScheduleAddr: *scheduleAddr,
					WorkspaceID:  *workspaceID,
				}
				if text, ok := serveFailure.Load().(string); ok {
					data.ServeError = text
				}
				return data
			},
		})
		_ = srv.Close()
		serveErr := <-errCh
		log.SetOutput(os.Stderr)
		if runErr != nil {
			log.Fatal(runErr)
		}
		if serveErr != nil {
			log.Fatal(serveErr)
		}
		return
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
