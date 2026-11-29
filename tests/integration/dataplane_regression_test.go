package integration

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"developer-mount/internal/client"
	"developer-mount/internal/server"
)

func TestConcurrentUniqueSavesReadBackTheirPayload(t *testing.T) {
	root := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = root
	srv.WatchInterval = 100 * time.Millisecond
	go func() { _ = srv.Serve(ln) }()

	const workers = 4
	const iterations = 20
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for id := 0; id < workers; id++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			cli := client.New(ln.Addr().String())
			if err := cli.Connect(); err != nil {
				errCh <- err
				return
			}
			defer cli.Close()
			if _, err := cli.Hello(); err != nil {
				errCh <- err
				return
			}
			if _, err := cli.Auth(testAuthToken); err != nil {
				errCh <- err
				return
			}
			if _, err := cli.CreateSession(fmt.Sprintf("save-%d", id), 30); err != nil {
				errCh <- err
				return
			}
			for n := 0; n < iterations; n++ {
				payload := fmt.Sprintf("worker-%d-iter-%d", id, n)
				tmpName := fmt.Sprintf("save-%d-%04d.tmp", id, n)
				finalName := fmt.Sprintf("save-%d-%04d.txt", id, n)
				created, err := cli.Create(cli.RootNodeID, tmpName, false)
				if err != nil {
					errCh <- fmt.Errorf("create %s: %w", tmpName, err)
					return
				}
				if _, err := cli.Write(created.HandleID, 0, []byte(payload)); err != nil {
					errCh <- fmt.Errorf("write %s: %w", tmpName, err)
					return
				}
				if _, err := cli.Flush(created.HandleID); err != nil {
					errCh <- fmt.Errorf("flush %s: %w", tmpName, err)
					return
				}
				if _, err := cli.CloseHandle(created.HandleID); err != nil {
					errCh <- fmt.Errorf("close %s: %w", tmpName, err)
					return
				}
				if _, err := cli.Rename(cli.RootNodeID, tmpName, cli.RootNodeID, finalName, false); err != nil {
					errCh <- fmt.Errorf("rename %s: %w", finalName, err)
					return
				}
				lookup, err := cli.Lookup(cli.RootNodeID, finalName)
				if err != nil {
					errCh <- fmt.Errorf("lookup %s: %w", finalName, err)
					return
				}
				opened, err := cli.OpenRead(lookup.Entry.NodeID)
				if err != nil {
					errCh <- fmt.Errorf("open %s: %w", finalName, err)
					return
				}
				readResp, err := cli.Read(opened.HandleID, 0, 256)
				if err != nil {
					errCh <- fmt.Errorf("read %s: %w", finalName, err)
					return
				}
				if _, err := cli.CloseHandle(opened.HandleID); err != nil {
					errCh <- fmt.Errorf("close read %s: %w", finalName, err)
					return
				}
				if string(readResp.Data) != payload {
					errCh <- fmt.Errorf("payload %s = %q, want %q", finalName, readResp.Data, payload)
					return
				}
			}
		}(id)
	}
	wg.Wait()
	close(errCh)
	failures := 0
	for err := range errCh {
		t.Errorf("save worker: %v", err)
		failures++
	}
	if failures == 0 {
		t.Logf("%d create-write-flush-close-rename-lookup-open sequences read back their own payloads", workers*iterations)
	}
}

func TestDirectoryOpenWhileMutatingStaysInsideClientTimeout(t *testing.T) {
	root := t.TempDir()
	const seeded = 2500
	for i := 0; i < seeded; i++ {
		name := fmt.Sprintf("seed-%04d.txt", i)
		if err := os.WriteFile(filepath.Join(root, name), []byte("s"), 0o644); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", name, err)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = root
	srv.DisableWatch = true
	go func() { _ = srv.Serve(ln) }()

	cli := client.New(ln.Addr().String())
	if err := cli.Connect(); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	if _, err := cli.Hello(); err != nil {
		t.Fatalf("Hello() error = %v", err)
	}
	if _, err := cli.Auth(testAuthToken); err != nil {
		t.Fatalf("Auth() error = %v", err)
	}
	if _, err := cli.CreateSession("dir-open", 30); err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}

	stop := make(chan struct{})
	startedMut := make(chan struct{})
	var mutateWG sync.WaitGroup
	mutateWG.Add(1)
	go func() {
		defer mutateWG.Done()
		mut := client.New(ln.Addr().String())
		if err := mut.Connect(); err != nil {
			return
		}
		defer mut.Close()
		if _, err := mut.Hello(); err != nil {
			return
		}
		if _, err := mut.Auth(testAuthToken); err != nil {
			return
		}
		if _, err := mut.CreateSession("dir-mutate", 30); err != nil {
			return
		}
		for n := 0; ; n++ {
			select {
			case <-stop:
				return
			default:
			}
			name := fmt.Sprintf("mut-%04d.txt", n)
			created, err := mut.Create(mut.RootNodeID, name, false)
			if err != nil {
				return
			}
			if _, err := mut.Write(created.HandleID, 0, []byte("m")); err != nil {
				return
			}
			if _, err := mut.Flush(created.HandleID); err != nil {
				return
			}
			if _, err := mut.CloseHandle(created.HandleID); err != nil {
				return
			}
			if n == 0 {
				close(startedMut)
			}
		}
	}()
	select {
	case <-startedMut:
	case <-time.After(10 * time.Second):
		close(stop)
		mutateWG.Wait()
		t.Fatal("mutator did not create a file")
	}

	started := time.Now()
	dirResp, err := cli.OpenDir(cli.RootNodeID)
	elapsed := time.Since(started)
	close(stop)
	mutateWG.Wait()
	if err != nil {
		t.Fatalf("OpenDir() error = %v after %s", err, elapsed)
	}
	if elapsed >= 10*time.Second {
		t.Fatalf("OpenDir() took %s, want < 10s", elapsed)
	}
	seedCount := 0
	var cookie uint64
	for {
		listing, err := cli.ReadDir(dirResp.DirCursorID, cookie, 4096)
		if err != nil {
			t.Fatalf("ReadDir() error = %v", err)
		}
		for _, entry := range listing.Entries {
			if len(entry.Name) >= 5 && entry.Name[:5] == "seed-" {
				seedCount++
			}
		}
		if listing.EOF {
			break
		}
		if listing.NextCookie == cookie {
			t.Fatal("ReadDir did not advance")
		}
		cookie = listing.NextCookie
	}
	if _, err := cli.CloseDir(dirResp.DirCursorID); err != nil {
		t.Fatalf("CloseDir() error = %v", err)
	}
	if seedCount < seeded {
		t.Fatalf("seeded directory entries = %d, want at least %d", seedCount, seeded)
	}
	t.Logf("OpenDir finished in %s and returned %d seed entries", elapsed, seedCount)
}
