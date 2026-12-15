package integration

import (
	"bytes"
	"log"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"developer-mount/internal/client"
	"developer-mount/internal/protocol"
	"developer-mount/internal/schedule"
)

const transferBlock = 4 << 20 // server limit per read or write

func transferPayload(size int) []byte {
	data := make([]byte, size)
	_, _ = rand.NewChaCha8([32]byte{1}).Read(data)
	return data
}

func scheduledTransfer(t testing.TB, via string) (*client.Client, *schedule.Endpoint, *schedule.Service) {
	t.Helper()
	bridge, tlsConfig := startTLSWorkspace(t)
	svc, scheduler := startScheduler(t)
	// Disable TCP candidates. Only the UDP case advertises a punch socket.
	var udp []string
	if via == "relay" {
		udp = []string{}
	}
	registerWorkspace(t, scheduler, "transfer", bridge, []string{}, udp)
	ep := openClientEndpoint(t, scheduler, "transfer", nil, udp, svc)
	c, _ := exchangeSession(t, ep.Addr, tlsConfig, "transfer-"+via)
	t.Cleanup(func() { _ = c.Close() })
	if !slices.Contains(c.SnapshotState().ServerCapabilities, protocol.FeatureBinaryData) {
		t.Fatal("missing binary data capability")
	}
	if q := ep.Quality(); q.Active != 1 || q.Via != via {
		t.Fatalf("want one %s stream, got %+v", via, q)
	}
	return c, ep, svc
}

func TestScheduledBinaryTransfer(t *testing.T) {
	data := transferPayload(transferBlock + (256 << 10) + 37)
	for _, via := range []string{"udp", "relay"} {
		t.Run(via, func(t *testing.T) {
			c, ep, svc := scheduledTransfer(t, via)
			file, err := c.Create(c.RootNodeID, "large.bin", false)
			if err != nil {
				t.Fatal(err)
			}
			for offset := 0; offset < len(data); offset += transferBlock {
				end := min(offset+transferBlock, len(data))
				w, err := c.Write(file.HandleID, int64(offset), data[offset:end])
				if err != nil || w.BytesWritten != end-offset || w.NewSize != int64(end) {
					t.Fatalf("write [%d,%d) returned %+v, err %v", offset, end, w, err)
				}
			}
			if _, err := c.Flush(file.HandleID); err != nil {
				t.Fatal(err)
			}
			if _, err := c.CloseHandle(file.HandleID); err != nil {
				t.Fatal(err)
			}
			h, err := c.OpenRead(file.Entry.NodeID)
			if err != nil {
				t.Fatal(err)
			}
			// The middle read spans the write boundary. The last requests
			// more than remains so a short read must also report EOF.
			offset := 0
			for _, size := range []int{(128 << 10) + 13, transferBlock, 256 << 10} {
				end := min(offset+size, len(data))
				r, err := c.Read(h.HandleID, int64(offset), uint32(size))
				if err != nil || r.Offset != int64(offset) || r.EOF != (end == len(data)) || !bytes.Equal(r.Data, data[offset:end]) {
					t.Fatalf("read [%d,%d) returned offset=%d len=%d eof=%t, err %v", offset, end, r.Offset, len(r.Data), r.EOF, err)
				}
				offset = end
			}
			if _, err := c.CloseHandle(h.HandleID); err != nil {
				t.Fatal(err)
			}

			q := ep.Quality()
			n := int64(len(data))
			// Allow TLS and framing overhead but catch accidental base64
			// encoding even if the server still advertises binary data.
			if q.UploadBytes < n || q.DownloadBytes < n || q.UploadBytes > n+n/4 || q.DownloadBytes > n+n/4 {
				t.Fatalf("unexpected wire bytes for %d file bytes each way: %+v", n, q)
			}
			peer, relay := svc.PeerBytes(), svc.RelayBytes()
			if via == "udp" {
				if q.UDP == nil || q.UDP.SentPackets == 0 || peer < 2*n || relay != 0 {
					t.Fatalf("unexpected UDP traffic peer=%d relay=%d quality=%+v", peer, relay, q)
				}
			} else if q.UDP != nil || relay < 2*n || peer != 0 {
				t.Fatalf("unexpected relay traffic peer=%d relay=%d quality=%+v", peer, relay, q)
			}
		})
	}
}

func TestScheduledRelayBandwidth(t *testing.T) {
	const size, rate = 128 << 10, 1 << 20
	bridge, cfg := startTLSWorkspace(t)
	svc, addr := startSchedulerWithLimits(t, schedule.RelayLimits{BytesPerSecond: rate, MaxSessions: 2})
	registerWorkspace(t, addr, "limited", bridge, []string{}, []string{})
	start := time.Now()
	t.Run("clients", func(t *testing.T) {
		for _, name := range []string{"one", "two"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				ep := openClientEndpoint(t, addr, "limited", nil, nil, svc)
				c, _ := exchangeSession(t, ep.Addr, cfg.Clone(), name)
				defer c.Close()
				h, err := c.Create(c.RootNodeID, name, false)
				if err != nil {
					t.Fatal(err)
				}
				defer c.CloseHandle(h.HandleID)
				data := bytes.Repeat([]byte{name[0]}, size)
				if _, err := c.Write(h.HandleID, 0, data); err != nil {
					t.Fatal(err)
				}
				read, err := c.Read(h.HandleID, 0, size)
				if err != nil || !bytes.Equal(read.Data, data) {
					t.Fatalf("unexpected limited read, got %d bytes: %v", len(read.Data), err)
				}
			})
		}
	})
	// Four transfers share a 1 MiB/s limit and an initial 20 ms credit.
	elapsed := time.Since(start)
	t.Logf("two clients transferred %d file bytes in %v", 4*size, elapsed)
	if elapsed < 480*time.Millisecond || svc.RelayBytes() < 4*size || svc.PeerBytes() != 0 {
		t.Fatalf("relay did not share its budget: relay=%d direct=%d", svc.RelayBytes(), svc.PeerBytes())
	}
}

// BenchmarkScheduledRelayTransfer measures one 4 MiB write and one 4 MiB
// read over a live TLS session. Setup and handle teardown are outside b.Loop.
func BenchmarkScheduledRelayTransfer(b *testing.B) {
	// Keep the server's startup message out of the benchmark result line.
	defer log.SetOutput(log.Writer())
	log.SetOutput(b.Output())
	c, _, svc := scheduledTransfer(b, "relay")
	file, err := c.Create(c.RootNodeID, "benchmark.bin", false)
	if err != nil {
		b.Fatal(err)
	}
	data := transferPayload(transferBlock)
	b.SetBytes(2 * transferBlock)
	b.ReportAllocs()
	for b.Loop() {
		data[0]++ // Make a stale read distinguishable from the latest write.
		w, err := c.Write(file.HandleID, 0, data)
		if err != nil || w.BytesWritten != len(data) {
			b.Fatalf("write returned %+v, err %v", w, err)
		}
		r, err := c.Read(file.HandleID, 0, transferBlock)
		if err != nil || !bytes.Equal(r.Data, data) {
			b.Fatalf("read returned %d bytes, err %v", len(r.Data), err)
		}
	}
	if _, err := c.CloseHandle(file.HandleID); err != nil {
		b.Fatal(err)
	}
	if svc.RelayBytes() < 2*transferBlock*int64(b.N) || svc.PeerBytes() != 0 {
		b.Fatalf("unexpected relay traffic peer=%d relay=%d", svc.PeerBytes(), svc.RelayBytes())
	}
}
