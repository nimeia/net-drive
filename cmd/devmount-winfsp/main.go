package main

import (
	"context"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/materialize"
	"developer-mount/internal/mountcore"
	"developer-mount/internal/protocol"
	"developer-mount/internal/winclient"
	"developer-mount/internal/winclientdiag"
	"developer-mount/internal/winclientlog"
	"developer-mount/internal/winclientrecovery"
	"developer-mount/internal/winclientruntime"
	"developer-mount/internal/winclientsmoke"
	"developer-mount/internal/winfsp"
	adapterpkg "developer-mount/internal/winfsp/adapter"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:17890", "server address")
	token := flag.String("token", os.Getenv("DEVMOUNT_AUTH_TOKEN"), "authentication token (or set DEVMOUNT_AUTH_TOKEN)")
	tlsCA := flag.String("tls-ca", "", "optional PEM CA bundle for TLS")
	tlsServerName := flag.String("tls-server-name", "", "TLS server name override")
	tlsInsecure := flag.Bool("tls-insecure-skip-verify", false, "skip TLS certificate verification (development only)")
	clientInstanceID := flag.String("client-instance", "winfsp-smoke", "client instance id")
	op := flag.String("op", "volume", "operation: volume|getattr|readdir|read|mount|materialize|selfcheck|export-diagnostics")
	path := flag.String("path", "/", "mount-relative path")
	offset := flag.Int64("offset", 0, "read offset")
	length := flag.Uint("length", 64, "read length")
	maxEntries := flag.Uint("max-entries", 32, "max directory entries")
	mountPoint := flag.String("mount-point", "M:", "winfsp mount point (windows only for -op mount)")
	volumePrefix := flag.String("volume-prefix", "", "optional WinFsp network volume prefix")
	localPath := flag.String("local-path", "devmount-local", "local target path for -op materialize")
	hostBackend := flag.String("host-backend", "", "host backend: empty for Cgofuse, or auto|preflight|dispatcher-v1")
	diagnosticsPath := flag.String("diagnostics-path", "devmount-diagnostics.zip", "output zip path for -op export-diagnostics")
	readOnly := flag.Bool("read-only", false, "mount the volume read-only")
	flag.Parse()
	if *op == "selfcheck" || *op == "export-diagnostics" {
		runDiagnostics(*op, winclient.Config{
			Addr:             *addr,
			Token:            *token,
			ClientInstanceID: *clientInstanceID,
			MountPoint:       *mountPoint,
			VolumePrefix:     *volumePrefix,
			Path:             *path,
			LocalPath:        *localPath,
			HostBackend:      *hostBackend,
			Offset:           *offset,
			Length:           uint32(*length),
			MaxEntries:       uint32(*maxEntries),
			LeaseSeconds:     30,
		}.Normalized(), *diagnosticsPath)
		return
	}
	if *token == "" {
		log.Fatal("authentication token is required; use -token or DEVMOUNT_AUTH_TOKEN")
	}
	cli := clientcore.New(*addr)
	if *tlsCA != "" || *tlsServerName != "" || *tlsInsecure {
		tlsConfig, err := clientcore.LoadTLSConfig(*tlsCA, *tlsServerName, *tlsInsecure)
		if err != nil {
			log.Fatal(err)
		}
		cli.TLSConfig = tlsConfig
	}
	if err := cli.Connect(); err != nil {
		log.Fatal(err)
	}
	defer cli.Close()
	if _, err := cli.Hello(); err != nil {
		log.Fatal(err)
	}
	if _, err := cli.Auth(*token); err != nil {
		log.Fatal(err)
	}
	if _, err := cli.CreateSession(*clientInstanceID, 30); err != nil {
		log.Fatal(err)
	}
	if _, err := cli.Heartbeat(); err != nil {
		log.Fatal(err)
	}
	mount := mountcore.New(cli, mountcore.Options{RootNodeID: cli.RootNodeID, VolumeName: "devmount", ReadOnly: *readOnly})
	adapter := adapterpkg.New(mount)
	callbacks := winfsp.NewCallbacks(adapter)
	switch *op {
	case "volume":
		info, status := callbacks.GetVolumeInfo()
		if status != winfsp.StatusSuccess {
			log.Fatalf("GetVolumeInfo status=0x%08x", uint32(status))
		}
		fmt.Printf("volume: name=%s readonly=%v case_sensitive=%v max_component=%d\n", info.Name, info.ReadOnly, info.CaseSensitive, info.MaxComponentLength)
	case "getattr":
		info, status := callbacks.GetFileInfo(*path)
		if status != winfsp.StatusSuccess {
			log.Fatalf("GetFileInfo(%s) status=0x%08x", *path, uint32(status))
		}
		fmt.Printf("getattr: path=%s node=%d dir=%v size=%d mode=%o\n", info.Path, info.NodeID, info.IsDirectory, info.Size, info.Mode)
	case "readdir":
		handle, status := callbacks.OpenDirectory(*path)
		if status != winfsp.StatusSuccess {
			log.Fatalf("OpenDirectory(%s) status=0x%08x", *path, uint32(status))
		}
		defer func() { _ = callbacks.Close(handle.HandleID) }()
		page, status := callbacks.ReadDirectory(handle.HandleID, 0, uint32(*maxEntries))
		if status != winfsp.StatusSuccess {
			log.Fatalf("ReadDirectory(%s) status=0x%08x", *path, uint32(status))
		}
		fmt.Printf("readdir: path=%s eof=%v next_cookie=%d entries=%d\n", handle.Info.Path, page.EOF, page.NextCookie, len(page.Entries))
		for _, entry := range page.Entries {
			fmt.Printf("- %s node=%d dir=%v size=%d\n", entry.Path, entry.NodeID, entry.IsDirectory, entry.Size)
		}
	case "read":
		handle, status := callbacks.Open(*path)
		if status != winfsp.StatusSuccess {
			log.Fatalf("Open(%s) status=0x%08x", *path, uint32(status))
		}
		defer func() { _ = callbacks.Close(handle.HandleID) }()
		data, eof, status := callbacks.Read(handle.HandleID, *offset, uint32(*length))
		if status != winfsp.StatusSuccess {
			log.Fatalf("Read(%s) status=0x%08x", *path, uint32(status))
		}
		fmt.Printf("read: path=%s offset=%d eof=%v bytes=%d\n", handle.Info.Path, *offset, eof, len(data))
		fmt.Printf("hex=%s\n", hex.EncodeToString(data))
		fmt.Printf("text=%q\n", string(data))
	case "materialize":
		stats, err := materialize.New(mount, uint32(*length), uint32(*maxEntries)).Sync(context.Background(), *path, *localPath)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("materialize: remote=%s local=%s directories=%d files=%d bytes=%d\n", *path, *localPath, stats.Directories, stats.Files, stats.Bytes)
	case "mount":
		host := winfsp.NewHost(winfsp.HostConfig{MountPoint: *mountPoint, VolumePrefix: *volumePrefix, Backend: *hostBackend}, adapter)
		signalCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		ctx, cancel := context.WithCancel(signalCtx)
		if os.Getenv("DEVMOUNT_STOP_ON_STDIN_CLOSE") == "1" {
			// The desktop manager owns the write end. EOF also covers parent exit.
			go func() {
				_, _ = io.Copy(io.Discard, os.Stdin)
				cancel()
			}()
		}
		maintenanceErr := make(chan error, 1)
		watchErr := make(chan error, 1)
		go func() {
			err := cli.MaintainSession(ctx, clientcore.MaintenanceOptions{
				AuthToken: *token,
				OnRecovered: func(report clientcore.RecoveryReport) error {
					mount.ApplyRecovery(report)
					return nil
				},
			})
			maintenanceErr <- err
			if err != nil {
				cancel()
			}
		}()
		go func() {
			watchErr <- cli.MaintainWatch(ctx, clientcore.WatchOptions{
				InvalidateOnOverflow: true,
				NodeID:               cli.RootNodeID,
				Recursive:            true,
				OnEvents: func(events []protocol.WatchEvent) error {
					mount.InvalidateEvents(events)
					return nil
				},
				OnResync: func(protocol.ResyncResp) error {
					mount.InvalidateAll()
					return nil
				},
			})
		}()
		hostErr := host.Run(ctx)
		cancel()
		maintErr := <-maintenanceErr
		watchLoopErr := <-watchErr
		// WinFsp has stopped issuing callbacks, so these handles are stable.
		flushErr := cli.FlushWritableHandles()
		if hostErr != nil {
			log.Fatal(hostErr)
		}
		if flushErr != nil {
			log.Fatal(flushErr)
		}
		if maintErr != nil {
			log.Fatal(maintErr)
		}
		if watchLoopErr != nil {
			log.Fatal(watchLoopErr)
		}
		if err := signalCtx.Err(); err != nil && err != context.Canceled {
			log.Fatal(err)
		}
	default:
		log.Fatalf("unsupported -op %q", *op)
	}
}

func runDiagnostics(op string, cfg winclient.Config, diagnosticsPath string) {
	logger, err := winclientlog.OpenDefault()
	if err != nil {
		log.Fatal(err)
	}
	tail, _ := logger.Tail(16 * 1024)
	recovery, _ := winclientrecovery.OpenDefault()
	recoveryState, _ := recovery.Load()
	report := winclientdiag.NewChecker().Run(context.Background(), cfg, winclientruntime.Snapshot{RequestedBackend: cfg.HostBackend}, "", logger.Path(), recovery.Path(), recoveryState, tail, winclientsmoke.DefaultExplorerSmoke())
	if op == "selfcheck" {
		fmt.Print(report.Text())
		return
	}
	outputPath, err := winclientdiag.Export(diagnosticsPath, report)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("diagnostics exported to %s\n\n%s", outputPath, report.Text())
}
