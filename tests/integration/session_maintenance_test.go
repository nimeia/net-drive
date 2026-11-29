package integration

import (
	"context"
	"net"
	"testing"
	"time"

	"developer-mount/internal/client"
	"developer-mount/internal/clientcore"
	"developer-mount/internal/server"
)

func TestMaintainSessionReconnectsAndRecoversTrackedObjects(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = t.TempDir()
	go func() { _ = srv.Serve(ln) }()

	cli := client.New(ln.Addr().String())
	if err := cli.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	if _, err := cli.Hello(); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Auth(testAuthToken); err != nil {
		t.Fatal(err)
	}
	session, err := cli.CreateSession("maintenance-client", 3)
	if err != nil {
		t.Fatal(err)
	}
	created, err := cli.Create(cli.RootNodeID, "tracked.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	watch, err := cli.Subscribe(cli.RootNodeID, true)
	if err != nil {
		t.Fatal(err)
	}
	dirCursor, err := cli.OpenDir(cli.RootNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	recovered := make(chan clientcore.RecoveryReport, 1)
	done := make(chan error, 1)
	go func() {
		done <- cli.MaintainSession(ctx, clientcore.MaintenanceOptions{
			AuthToken:  testAuthToken,
			RetryDelay: 20 * time.Millisecond,
			OnRecovered: func(report clientcore.RecoveryReport) error {
				recovered <- report
				return nil
			},
		})
	}()

	var report clientcore.RecoveryReport
	select {
	case report = <-recovered:
	case err := <-done:
		t.Fatalf("MaintainSession() exited before recovery: %v", err)
	case <-time.After(6 * time.Second):
		cancel()
		t.Fatal("timed out waiting for session recovery")
	}
	if report.SessionID != session.SessionID || report.Recreated {
		t.Fatalf("recovery session = %+v, want resumed session %d", report, session.SessionID)
	}
	if len(report.Handles) != 1 || report.Handles[0].PreviousHandleID != created.HandleID || report.Handles[0].HandleID == created.HandleID {
		t.Fatalf("recovered handles = %+v", report.Handles)
	}
	if len(report.Watches) != 1 || report.Watches[0].PreviousWatchID != watch.WatchID || report.Watches[0].WatchID == watch.WatchID {
		t.Fatalf("recovered watches = %+v", report.Watches)
	}
	if len(report.DirCursors) != 1 || report.DirCursors[0].PreviousDirCursorID != dirCursor.DirCursorID || report.DirCursors[0].DirCursorID == dirCursor.DirCursorID {
		t.Fatalf("recovered directory cursors = %+v", report.DirCursors)
	}
	state := cli.SnapshotState()
	if _, ok := state.TrackedHandles[report.Handles[0].HandleID]; !ok {
		t.Fatalf("recovered handle missing from client state: %+v", state.TrackedHandles)
	}
	if _, ok := state.TrackedWatches[report.Watches[0].WatchID]; !ok {
		t.Fatalf("recovered watch missing from client state: %+v", state.TrackedWatches)
	}
	if _, ok := state.TrackedDirCursors[report.DirCursors[0].DirCursorID]; !ok {
		t.Fatalf("recovered directory cursor missing from client state: %+v", state.TrackedDirCursors)
	}
	if _, err := cli.ReadDir(report.DirCursors[0].DirCursorID, 0, 16); err != nil {
		t.Fatalf("ReadDir(recovered cursor) error = %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("MaintainSession() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("MaintainSession() did not stop")
	}
}
