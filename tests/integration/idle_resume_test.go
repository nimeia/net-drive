package integration

import (
	"context"
	"fmt"
	"net"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"developer-mount/internal/client"
	"developer-mount/internal/protocol"
	"developer-mount/internal/server"
)

// TestMountedIdleThenResume keeps a session, an open read handle, and a
// directory cursor alive with heartbeats, stays quiet, then uses them again.
// A second session sends nothing and must expire. The wall-clock wait is the
// point, so the test stays out of the default suite.
//
//	DEVMOUNT_IDLE_RESUME=1
//	DEVMOUNT_IDLE_DURATION=5m   # optional, default 5m
func TestMountedIdleThenResume(t *testing.T) {
	if os.Getenv("DEVMOUNT_IDLE_RESUME") == "" {
		t.Skip("set DEVMOUNT_IDLE_RESUME=1 to run the mounted idle then resume check")
	}
	idle := 5 * time.Minute
	if raw := os.Getenv("DEVMOUNT_IDLE_DURATION"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			t.Fatalf("DEVMOUNT_IDLE_DURATION: %v", err)
		}
		if parsed < time.Second {
			t.Fatalf("DEVMOUNT_IDLE_DURATION = %s, want at least 1s", parsed)
		}
		idle = parsed
	}

	root := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = root
	go func() { _ = srv.Serve(ln) }()
	time.Sleep(50 * time.Millisecond)

	addr := ln.Addr().String()
	holder := dialSession(t, addr, "idle-holder", 30)
	watchCli := dialSession(t, addr, "idle-watch", 30)
	sub, err := watchCli.Subscribe(watchCli.RootNodeID, true)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watchErr := make(chan error, 1)
	go drainWatch(ctx, watchCli, sub.WatchID, sub.StartSeq, watchErr)

	const beforePayload = "before-idle-bytes"
	writeNamedFile(t, holder, "before-idle.txt", beforePayload)
	lookup, err := holder.Lookup(holder.RootNodeID, "before-idle.txt")
	if err != nil {
		t.Fatalf("Lookup(before-idle) error = %v", err)
	}
	opened, err := holder.OpenRead(lookup.Entry.NodeID)
	if err != nil {
		t.Fatalf("OpenRead(before-idle) error = %v", err)
	}
	readHandle := opened.HandleID

	burstCreates(t, addr, "warm", 4, 20)
	waitWatchCaughtUp(t, srv, watchCli.SessionID, sub.WatchID, watchErr)

	dir, err := holder.OpenDir(holder.RootNodeID)
	if err != nil {
		t.Fatalf("OpenDir() error = %v", err)
	}
	namesBefore := readAllDirNames(t, holder, dir.DirCursorID)
	if !containsName(namesBefore, "before-idle.txt") {
		t.Fatalf("directory snapshot = %v, missing before-idle.txt", namesBefore)
	}
	t.Logf("open dir snapshot entries=%d", len(namesBefore))

	const quietPayload = "quiet-idle-bytes"
	quiet := dialSession(t, addr, "idle-quiet", 30)
	writeNamedFile(t, quiet, "quiet.txt", quietPayload)
	waitWatchCaughtUp(t, srv, watchCli.SessionID, sub.WatchID, watchErr)

	started := time.Now()
	logIdle(t, "idle-start", time.Since(started), srv)
	nextHeartbeat := time.Now()
	nextLog := started.Add(30 * time.Second)
	deadline := started.Add(idle)
	for time.Now().Before(deadline) {
		if err := takeWatchErr(watchErr); err != nil {
			t.Fatalf("watch loop during idle: %v", err)
		}
		if !time.Now().Before(nextHeartbeat) {
			if _, err := holder.Heartbeat(); err != nil {
				t.Fatalf("Heartbeat(holder) during idle: %v", err)
			}
			nextHeartbeat = time.Now().Add(10 * time.Second)
		}
		if !time.Now().Before(nextLog) {
			logIdle(t, "idle", time.Since(started), srv)
			nextLog = time.Now().Add(30 * time.Second)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if _, err := holder.Heartbeat(); err != nil {
		t.Fatalf("Heartbeat(holder) after idle: %v", err)
	}
	endIdle := srv.SnapshotRuntime(time.Now())
	logIdle(t, "idle-end", time.Since(started), srv)
	if endIdle.Sessions.Active != 2 {
		t.Fatalf("active sessions after idle = %d, want 2 (holder and watch)", endIdle.Sessions.Active)
	}
	if endIdle.Metadata.Handles != 1 {
		t.Fatalf("handles after idle = %d, want 1", endIdle.Metadata.Handles)
	}
	if endIdle.Metadata.DirCursors != 1 {
		t.Fatalf("dir cursors after idle = %d, want 1", endIdle.Metadata.DirCursors)
	}
	if endIdle.Journal.MaxWatchBacklog >= srv.JournalRetention {
		t.Fatalf("watch backlog after idle = %d, retention %d", endIdle.Journal.MaxWatchBacklog, srv.JournalRetention)
	}

	held, err := holder.Read(readHandle, 0, 256)
	if err != nil {
		t.Fatalf("Read(held handle) error = %v", err)
	}
	if string(held.Data) != beforePayload {
		t.Fatalf("held handle = %q, want %q", held.Data, beforePayload)
	}
	namesAfter := readAllDirNames(t, holder, dir.DirCursorID)
	if len(namesAfter) != len(namesBefore) || !containsName(namesAfter, "before-idle.txt") {
		t.Fatalf("dir cursor after idle = %v, want the same %d names", namesAfter, len(namesBefore))
	}

	burstCreates(t, addr, "resume", 4, 20)
	const afterPayload = "after-idle-bytes"
	writeNamedFile(t, holder, "after-idle.txt", afterPayload)
	if got := readNamedFile(t, holder, "after-idle.txt"); got != afterPayload {
		t.Fatalf("after-idle.txt = %q, want %q", got, afterPayload)
	}
	if got := readNamedFile(t, holder, "before-idle.txt"); got != beforePayload {
		t.Fatalf("before-idle.txt = %q, want %q", got, beforePayload)
	}
	fresh, err := holder.OpenDir(holder.RootNodeID)
	if err != nil {
		t.Fatalf("OpenDir(after resume) error = %v", err)
	}
	freshNames := readAllDirNames(t, holder, fresh.DirCursorID)
	if !containsName(freshNames, "after-idle.txt") || !containsName(freshNames, "quiet.txt") {
		t.Fatalf("fresh directory = %v, missing resumed files", freshNames)
	}
	if _, err := holder.CloseDir(fresh.DirCursorID); err != nil {
		t.Fatalf("CloseDir(fresh) error = %v", err)
	}
	waitWatchCaughtUp(t, srv, watchCli.SessionID, sub.WatchID, watchErr)

	if _, err := holder.CloseHandle(readHandle); err != nil {
		t.Fatalf("CloseHandle(held) error = %v", err)
	}
	if _, err := holder.CloseDir(dir.DirCursorID); err != nil {
		t.Fatalf("CloseDir(held) error = %v", err)
	}
	closed := srv.SnapshotRuntime(time.Now())
	if closed.Metadata.Handles != 0 || closed.Metadata.DirCursors != 0 {
		t.Fatalf("after close handles=%d cursors=%d, want 0/0", closed.Metadata.Handles, closed.Metadata.DirCursors)
	}
	if closed.Journal.MaxWatchBacklog >= srv.JournalRetention {
		t.Fatalf("watch backlog after resume = %d, retention %d", closed.Journal.MaxWatchBacklog, srv.JournalRetention)
	}

	if _, err := quiet.Heartbeat(); err == nil {
		t.Fatal("quiet session accepted a heartbeat after a long silence")
	} else {
		t.Logf("quiet session after silence: %v", err)
	}
	revived := dialSession(t, addr, "idle-revived", 30)
	if got := readNamedFile(t, revived, "quiet.txt"); got != quietPayload {
		t.Fatalf("revived quiet.txt = %q, want %q", got, quietPayload)
	}
	if got := readNamedFile(t, revived, "before-idle.txt"); got != beforePayload {
		t.Fatalf("revived before-idle.txt = %q, want %q", got, beforePayload)
	}

	final := srv.SnapshotRuntime(time.Now())
	logIdle(t, "resume-done", time.Since(started), srv)
	t.Logf("faults net_closed=%d eof=%d unexpected=%d broken_pipe=%d conn_reset=%d read_timeout=%d logged=%d",
		final.Faults.SuppressedNetClosed, final.Faults.SuppressedEOF, final.Faults.SuppressedUnexpectedEOF,
		final.Faults.SuppressedBrokenPipe, final.Faults.SuppressedConnReset, final.Faults.SuppressedReadTimeout, final.Faults.Logged)
	if final.Faults.Logged != 0 {
		t.Fatalf("logged faults = %d, want 0", final.Faults.Logged)
	}
	// serverReadTimeout is 2 minutes. A silent connection past that deadline
	// is an expected read timeout, not a decode failure.
	if idle >= 2*time.Minute && final.Faults.SuppressedReadTimeout == 0 {
		t.Fatal("silent connection produced no read-timeout fault")
	}
}

// TestLoadSilenceThenHighLoad runs a concurrent save load, then leaves those
// connections silent for a long stretch, then runs a heavier save load.
// Sessions expire on their own during the silence. The wall-clock wait is the
// point, so the test stays out of the default suite.
//
//	DEVMOUNT_LOAD_SILENCE=1
//	DEVMOUNT_SILENCE_DURATION=1h   # optional, default 1h
func TestLoadSilenceThenHighLoad(t *testing.T) {
	if os.Getenv("DEVMOUNT_LOAD_SILENCE") == "" {
		t.Skip("set DEVMOUNT_LOAD_SILENCE=1 to run load, a long silence, then high load")
	}
	silence := time.Hour
	if raw := os.Getenv("DEVMOUNT_SILENCE_DURATION"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			t.Fatalf("DEVMOUNT_SILENCE_DURATION: %v", err)
		}
		if parsed < time.Second {
			t.Fatalf("DEVMOUNT_SILENCE_DURATION = %s, want at least 1s", parsed)
		}
		silence = parsed
	}

	root := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = root
	go func() { _ = srv.Serve(ln) }()
	time.Sleep(50 * time.Millisecond)
	addr := ln.Addr().String()

	const anchorPayload = "before-silence-bytes"
	anchor := dialSession(t, addr, "load-anchor", 30)
	writeNamedFile(t, anchor, "before-silence.txt", anchorPayload)

	loadWatch, loadSub := subscribeWatch(t, addr, "load-watch")
	loadCtx, stopLoadWatch := context.WithCancel(context.Background())
	loadWatchErr := make(chan error, 1)
	go drainWatch(loadCtx, loadWatch, loadSub.WatchID, loadSub.StartSeq, loadWatchErr)
	held := openSilentLoad(t, addr, "load", 8, 25)
	waitWatchCaughtUpWithin(t, srv, loadWatch.SessionID, loadSub.WatchID, loadWatchErr, 60*time.Second)
	stopLoadWatch()
	t.Logf("load finished held_connections=%d", len(held)+2)

	started := time.Now()
	logIdle(t, "silence-start", 0, srv)
	var baseG int
	var baseHeap uint64
	var baseLatest uint64
	var baselined bool
	for time.Now().Before(started.Add(silence)) {
		remaining := time.Until(started.Add(silence))
		if remaining <= 0 {
			break
		}
		step := time.Minute
		if remaining < step {
			step = remaining
		}
		time.Sleep(step)
		elapsed := time.Since(started)
		logIdle(t, "silence", elapsed, srv)
		if err := takeWatchErr(loadWatchErr); err != nil {
			t.Fatalf("load watch after stop: %v", err)
		}
		snap := srv.SnapshotRuntime(time.Now())
		if elapsed >= 45*time.Second {
			if snap.Sessions.Active != 0 {
				t.Fatalf("active sessions after %s of silence = %d, want 0", elapsed.Truncate(time.Second), snap.Sessions.Active)
			}
			if snap.Metadata.Handles != 0 || snap.Metadata.DirCursors != 0 {
				t.Fatalf("after %s of silence handles=%d cursors=%d, want 0/0", elapsed.Truncate(time.Second), snap.Metadata.Handles, snap.Metadata.DirCursors)
			}
			if snap.Faults.Logged != 0 {
				t.Fatalf("logged faults during silence = %d, want 0", snap.Faults.Logged)
			}
		}
		if !baselined && elapsed >= 5*time.Minute {
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			baseG = runtime.NumGoroutine()
			baseHeap = ms.HeapAlloc
			baseLatest = snap.Journal.LatestSeq
			baselined = true
			t.Logf("silence baseline goroutines=%d heap=%d latest=%d", baseG, baseHeap, baseLatest)
		}
	}
	endSnap := srv.SnapshotRuntime(time.Now())
	logIdle(t, "silence-end", time.Since(started), srv)
	if endSnap.Sessions.Active != 0 || endSnap.Metadata.Handles != 0 || endSnap.Metadata.DirCursors != 0 {
		t.Fatalf("silence end sessions=%d handles=%d cursors=%d, want 0/0/0", endSnap.Sessions.Active, endSnap.Metadata.Handles, endSnap.Metadata.DirCursors)
	}
	if endSnap.Faults.Logged != 0 {
		t.Fatalf("logged faults after silence = %d, want 0", endSnap.Faults.Logged)
	}
	if silence >= 2*time.Minute && endSnap.Faults.SuppressedReadTimeout == 0 {
		t.Fatal("silent connections produced no read-timeout fault")
	}
	if baselined {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		goroutines := runtime.NumGoroutine()
		if goroutines > baseG+15 {
			t.Fatalf("goroutines after silence = %d, baseline %d", goroutines, baseG)
		}
		if ms.HeapAlloc > baseHeap+(32<<20) {
			t.Fatalf("heap after silence = %d, baseline %d", ms.HeapAlloc, baseHeap)
		}
		if endSnap.Journal.LatestSeq > baseLatest+100 {
			t.Fatalf("journal latest moved during silence from %d to %d", baseLatest, endSnap.Journal.LatestSeq)
		}
		t.Logf("silence drift goroutines=%d heap=%d latest=%d", goroutines, ms.HeapAlloc, endSnap.Journal.LatestSeq)
	}

	highWatch, highSub := subscribeWatch(t, addr, "high-watch")
	highCtx, stopHighWatch := context.WithCancel(context.Background())
	defer stopHighWatch()
	highWatchErr := make(chan error, 1)
	go drainWatch(highCtx, highWatch, highSub.WatchID, highSub.StartSeq, highWatchErr)
	burstCreates(t, addr, "high", 16, 40)
	waitWatchCaughtUpWithin(t, srv, highWatch.SessionID, highSub.WatchID, highWatchErr, 60*time.Second)

	revived := dialSession(t, addr, "after-silence", 30)
	if got := readNamedFile(t, revived, "before-silence.txt"); got != anchorPayload {
		t.Fatalf("before-silence.txt = %q, want %q", got, anchorPayload)
	}
	if got := readNamedFile(t, revived, "load-0-00.txt"); got != "load-0-0" {
		t.Fatalf("load-0-00.txt = %q, want %q", got, "load-0-0")
	}
	if got := readNamedFile(t, revived, "high-0-00.txt"); got != "high-0-0" {
		t.Fatalf("high-0-00.txt = %q, want %q", got, "high-0-0")
	}
	stopHighWatch()
	time.Sleep(200 * time.Millisecond)
	final := srv.SnapshotRuntime(time.Now())
	logIdle(t, "high-load-done", time.Since(started), srv)
	t.Logf("faults net_closed=%d eof=%d unexpected=%d broken_pipe=%d conn_reset=%d read_timeout=%d logged=%d",
		final.Faults.SuppressedNetClosed, final.Faults.SuppressedEOF, final.Faults.SuppressedUnexpectedEOF,
		final.Faults.SuppressedBrokenPipe, final.Faults.SuppressedConnReset, final.Faults.SuppressedReadTimeout, final.Faults.Logged)
	if final.Faults.Logged != 0 {
		t.Fatalf("logged faults after high load = %d, want 0", final.Faults.Logged)
	}
	if final.Metadata.Handles != 0 || final.Metadata.DirCursors != 0 {
		t.Fatalf("after high load handles=%d cursors=%d, want 0/0", final.Metadata.Handles, final.Metadata.DirCursors)
	}
	if final.Journal.MaxWatchBacklog >= srv.JournalRetention {
		t.Fatalf("watch backlog after high load = %d, retention %d", final.Journal.MaxWatchBacklog, srv.JournalRetention)
	}
}

func dialSession(t *testing.T, addr, instance string, lease uint32) *client.Client {
	t.Helper()
	cli := client.New(addr)
	if err := cli.Connect(); err != nil {
		t.Fatalf("Connect(%s) error = %v", instance, err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	if _, err := cli.Hello(); err != nil {
		t.Fatalf("Hello(%s) error = %v", instance, err)
	}
	if _, err := cli.Auth(testAuthToken); err != nil {
		t.Fatalf("Auth(%s) error = %v", instance, err)
	}
	if _, err := cli.CreateSession(instance, lease); err != nil {
		t.Fatalf("CreateSession(%s) error = %v", instance, err)
	}
	return cli
}

func writeNamedFile(t *testing.T, cli *client.Client, name, payload string) {
	t.Helper()
	created, err := cli.Create(cli.RootNodeID, name, false)
	if err != nil {
		t.Fatalf("Create(%s) error = %v", name, err)
	}
	if _, err := cli.Write(created.HandleID, 0, []byte(payload)); err != nil {
		t.Fatalf("Write(%s) error = %v", name, err)
	}
	if _, err := cli.Flush(created.HandleID); err != nil {
		t.Fatalf("Flush(%s) error = %v", name, err)
	}
	if _, err := cli.CloseHandle(created.HandleID); err != nil {
		t.Fatalf("CloseHandle(%s) error = %v", name, err)
	}
}

func readNamedFile(t *testing.T, cli *client.Client, name string) string {
	t.Helper()
	lookup, err := cli.Lookup(cli.RootNodeID, name)
	if err != nil {
		t.Fatalf("Lookup(%s) error = %v", name, err)
	}
	opened, err := cli.OpenRead(lookup.Entry.NodeID)
	if err != nil {
		t.Fatalf("OpenRead(%s) error = %v", name, err)
	}
	resp, err := cli.Read(opened.HandleID, 0, 256)
	if err != nil {
		t.Fatalf("Read(%s) error = %v", name, err)
	}
	if _, err := cli.CloseHandle(opened.HandleID); err != nil {
		t.Fatalf("CloseHandle(%s) error = %v", name, err)
	}
	return string(resp.Data)
}

func readAllDirNames(t *testing.T, cli *client.Client, cursorID uint64) []string {
	t.Helper()
	var names []string
	var cookie uint64
	for {
		resp, err := cli.ReadDir(cursorID, cookie, 128)
		if err != nil {
			t.Fatalf("ReadDir() error = %v", err)
		}
		for _, entry := range resp.Entries {
			names = append(names, entry.Name)
		}
		if resp.EOF {
			return names
		}
		if resp.NextCookie <= cookie {
			t.Fatalf("ReadDir cookie stalled at %d", cookie)
		}
		cookie = resp.NextCookie
	}
}

func containsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

func burstCreates(t *testing.T, addr, phase string, workers, count int) {
	t.Helper()
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for id := 0; id < workers; id++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			instance := fmt.Sprintf("%s-%d", phase, id)
			cli := client.New(addr)
			if err := cli.Connect(); err != nil {
				errCh <- fmt.Errorf("%s connect: %w", instance, err)
				return
			}
			defer cli.Close()
			if _, err := cli.Hello(); err != nil {
				errCh <- fmt.Errorf("%s hello: %w", instance, err)
				return
			}
			if _, err := cli.Auth(testAuthToken); err != nil {
				errCh <- fmt.Errorf("%s auth: %w", instance, err)
				return
			}
			if _, err := cli.CreateSession(instance, 30); err != nil {
				errCh <- fmt.Errorf("%s session: %w", instance, err)
				return
			}
			for n := 0; n < count; n++ {
				name := fmt.Sprintf("%s-%d-%02d.txt", phase, id, n)
				payload := fmt.Sprintf("%s-%d-%d", phase, id, n)
				created, err := cli.Create(cli.RootNodeID, name, false)
				if err != nil {
					errCh <- fmt.Errorf("create %s: %w", name, err)
					return
				}
				if _, err := cli.Write(created.HandleID, 0, []byte(payload)); err != nil {
					errCh <- fmt.Errorf("write %s: %w", name, err)
					return
				}
				if _, err := cli.Flush(created.HandleID); err != nil {
					errCh <- fmt.Errorf("flush %s: %w", name, err)
					return
				}
				if _, err := cli.CloseHandle(created.HandleID); err != nil {
					errCh <- fmt.Errorf("close %s: %w", name, err)
					return
				}
				if got := readNamedFileNoTest(cli, name); got != payload {
					errCh <- fmt.Errorf("read %s = %q, want %q", name, got, payload)
					return
				}
			}
		}(id)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func readNamedFileNoTest(cli *client.Client, name string) string {
	lookup, err := cli.Lookup(cli.RootNodeID, name)
	if err != nil {
		return err.Error()
	}
	opened, err := cli.OpenRead(lookup.Entry.NodeID)
	if err != nil {
		return err.Error()
	}
	resp, err := cli.Read(opened.HandleID, 0, 256)
	if err != nil {
		_, _ = cli.CloseHandle(opened.HandleID)
		return err.Error()
	}
	if _, err := cli.CloseHandle(opened.HandleID); err != nil {
		return err.Error()
	}
	return string(resp.Data)
}

func drainWatch(ctx context.Context, cli *client.Client, watchID, after uint64, errCh chan<- error) {
	lastHeartbeat := time.Now()
	for {
		if ctx.Err() != nil {
			return
		}
		if time.Since(lastHeartbeat) >= 10*time.Second {
			if _, err := cli.Heartbeat(); err != nil {
				if ctx.Err() != nil {
					return
				}
				reportWatchErr(errCh, fmt.Errorf("watch heartbeat: %w", err))
				return
			}
			lastHeartbeat = time.Now()
		}
		poll, err := cli.PollEvents(watchID, after, 256)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			reportWatchErr(errCh, fmt.Errorf("watch poll: %w", err))
			return
		}
		if poll.Overflow || poll.NeedsResync {
			resync, err := cli.Resync(watchID)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				reportWatchErr(errCh, fmt.Errorf("watch resync: %w", err))
				return
			}
			ackSeq := resync.SnapshotSeq
			if after > ackSeq {
				ackSeq = after
			}
			if _, err := cli.AckEvents(watchID, ackSeq); err != nil {
				if ctx.Err() != nil {
					return
				}
				reportWatchErr(errCh, fmt.Errorf("watch ack resync %d: %w", ackSeq, err))
				return
			}
			after = ackSeq
			continue
		}
		if len(poll.Events) == 0 {
			timer := time.NewTimer(25 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		seq := poll.Events[0].EventSeq
		for _, evt := range poll.Events[1:] {
			if evt.EventSeq > seq {
				seq = evt.EventSeq
			}
			if evt.EventSeq > poll.LatestSeq {
				reportWatchErr(errCh, fmt.Errorf("delivered seq %d exceeds latest %d", evt.EventSeq, poll.LatestSeq))
				return
			}
		}
		if seq > poll.LatestSeq {
			reportWatchErr(errCh, fmt.Errorf("delivered seq %d exceeds latest %d", seq, poll.LatestSeq))
			return
		}
		if _, err := cli.AckEvents(watchID, seq); err != nil {
			if ctx.Err() != nil {
				return
			}
			reportWatchErr(errCh, fmt.Errorf("watch ack %d: %w", seq, err))
			return
		}
		after = seq
	}
}

func reportWatchErr(errCh chan<- error, err error) {
	select {
	case errCh <- err:
	default:
	}
}

func takeWatchErr(errCh <-chan error) error {
	select {
	case err := <-errCh:
		return err
	default:
		return nil
	}
}

func waitWatchCaughtUp(t *testing.T, srv *server.Server, sessionID, watchID uint64, errCh <-chan error) {
	t.Helper()
	waitWatchCaughtUpWithin(t, srv, sessionID, watchID, errCh, 20*time.Second)
}

func subscribeWatch(t *testing.T, addr, instance string) (*client.Client, protocol.SubscribeResp) {
	t.Helper()
	cli := dialSession(t, addr, instance, 30)
	sub, err := cli.Subscribe(cli.RootNodeID, true)
	if err != nil {
		t.Fatalf("Subscribe(%s) error = %v", instance, err)
	}
	return cli, sub
}

func openSilentLoad(t *testing.T, addr, phase string, workers, count int) []*client.Client {
	t.Helper()
	clients := make([]*client.Client, workers)
	var mu sync.Mutex
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for id := 0; id < workers; id++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			instance := fmt.Sprintf("%s-%d", phase, id)
			cli, err := connectSession(addr, instance, 30)
			if err != nil {
				errCh <- err
				return
			}
			mu.Lock()
			clients[id] = cli
			mu.Unlock()
			for n := 0; n < count; n++ {
				if n > 0 && n%10 == 0 {
					if _, err := cli.Heartbeat(); err != nil {
						errCh <- fmt.Errorf("%s heartbeat: %w", instance, err)
						return
					}
				}
				name := fmt.Sprintf("%s-%d-%02d.txt", phase, id, n)
				payload := fmt.Sprintf("%s-%d-%d", phase, id, n)
				created, err := cli.Create(cli.RootNodeID, name, false)
				if err != nil {
					errCh <- fmt.Errorf("create %s: %w", name, err)
					return
				}
				if _, err := cli.Write(created.HandleID, 0, []byte(payload)); err != nil {
					errCh <- fmt.Errorf("write %s: %w", name, err)
					return
				}
				if _, err := cli.Flush(created.HandleID); err != nil {
					errCh <- fmt.Errorf("flush %s: %w", name, err)
					return
				}
				if _, err := cli.CloseHandle(created.HandleID); err != nil {
					errCh <- fmt.Errorf("close %s: %w", name, err)
					return
				}
				if got := readNamedFileNoTest(cli, name); got != payload {
					errCh <- fmt.Errorf("read %s = %q, want %q", name, got, payload)
					return
				}
			}
			if _, err := cli.Heartbeat(); err != nil {
				errCh <- fmt.Errorf("%s final heartbeat: %w", instance, err)
			}
		}(id)
	}
	wg.Wait()
	close(errCh)
	for _, cli := range clients {
		if cli != nil {
			c := cli
			t.Cleanup(func() { _ = c.Close() })
		}
	}
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}
	return clients
}

func connectSession(addr, instance string, lease uint32) (*client.Client, error) {
	cli := client.New(addr)
	if err := cli.Connect(); err != nil {
		return nil, fmt.Errorf("%s connect: %w", instance, err)
	}
	if _, err := cli.Hello(); err != nil {
		_ = cli.Close()
		return nil, fmt.Errorf("%s hello: %w", instance, err)
	}
	if _, err := cli.Auth(testAuthToken); err != nil {
		_ = cli.Close()
		return nil, fmt.Errorf("%s auth: %w", instance, err)
	}
	if _, err := cli.CreateSession(instance, lease); err != nil {
		_ = cli.Close()
		return nil, fmt.Errorf("%s session: %w", instance, err)
	}
	return cli, nil
}

func waitWatchCaughtUpWithin(t *testing.T, srv *server.Server, sessionID, watchID uint64, errCh <-chan error, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if err := takeWatchErr(errCh); err != nil {
			t.Fatalf("watch loop: %v", err)
		}
		state, err := srv.Journal.PollForSession(sessionID, watchID, 0, 1)
		if err != nil {
			t.Fatalf("PollForSession() error = %v", err)
		}
		snap := srv.SnapshotRuntime(time.Now())
		if state.AckedSeq >= state.LatestSeq && snap.Journal.MaxWatchBacklog < srv.JournalRetention {
			t.Logf("watch caught up acked=%d latest=%d backlog=%d", state.AckedSeq, state.LatestSeq, snap.Journal.MaxWatchBacklog)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("watch not caught up acked=%d latest=%d backlog=%d retention=%d", state.AckedSeq, state.LatestSeq, snap.Journal.MaxWatchBacklog, srv.JournalRetention)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func logIdle(t *testing.T, label string, elapsed time.Duration, srv *server.Server) {
	t.Helper()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	snap := srv.SnapshotRuntime(time.Now())
	t.Logf("%s +%s goroutines=%d heap=%d sessions_active=%d expired=%d handles=%d cursors=%d backlog=%d events=%d latest=%d",
		label, elapsed.Truncate(time.Second), runtime.NumGoroutine(), ms.HeapAlloc,
		snap.Sessions.Active, snap.Sessions.Expired, snap.Metadata.Handles, snap.Metadata.DirCursors,
		snap.Journal.MaxWatchBacklog, snap.Journal.Events, snap.Journal.LatestSeq)
}
