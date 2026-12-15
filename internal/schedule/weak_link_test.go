package schedule

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"testing/synctest"
	"time"
)

// Serialize the forward path before applying propagation delay and jitter.
// Lost packets and retransmissions both consume capacity. The reverse path
// carries only small ACKs. All timings below use the Go test clock.
func TestUDPWeakLink(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		rtt, spacing, jitter time.Duration
		lossEvery            uint32
		deadline             time.Duration
	}{
		{name: "high RTT", rtt: 220 * time.Millisecond, deadline: time.Second},
		{name: "jitter", rtt: 100 * time.Millisecond, jitter: 24 * time.Millisecond, deadline: 600 * time.Millisecond},
		{name: "narrow", rtt: 80 * time.Millisecond, spacing: 20 * time.Millisecond, deadline: 2700 * time.Millisecond},
		{name: "loss", rtt: 120 * time.Millisecond, lossEvery: 25, deadline: 2800 * time.Millisecond},
		{name: "combined", rtt: 100 * time.Millisecond, spacing: 2 * time.Millisecond, jitter: 30 * time.Millisecond, lossEvery: 40, deadline: 2400 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				writer, reader, tx := simulatedStreams(t, tc.rtt/2)
				var next time.Time
				dropped := map[uint32]bool{}
				tx.deliver = func(packet []byte) {
					if packet[0] != 'D' {
						reader.handleDatagram(packet)
						return
					}
					seq := binary.BigEndian.Uint32(packet[1:])
					now := time.Now()
					if next.Before(now) {
						next = now
					}
					next = next.Add(tc.spacing)
					if tc.lossEvery > 0 && seq%tc.lossEvery == 7 && !dropped[seq] {
						dropped[seq] = true
						return
					}
					delay := next.Sub(now) + tc.rtt/2
					if seq%11 == 3 {
						delay += tc.jitter
					}
					b := bytes.Clone(packet)
					time.AfterFunc(delay, func() { reader.handleDatagram(b) })
				}
				payload := make([]byte, udpMaxWindow*udpPayload)
				for i := range payload {
					payload[i] = byte(i + i/udpPayload)
				}
				start := time.Now()
				got := make([]byte, len(payload))
				n, err := writer.Write(payload)
				elapsed, q := time.Since(start), writer.quality()
				t.Logf("elapsed=%v sent=%d losses=%d retries=%d window=%d RTT=%dms RTO=%dms", elapsed, q.SentPackets, len(dropped), q.Retransmits, q.Window, q.RTTMillis, q.RTOMillis)
				if err != nil || n != len(payload) {
					t.Fatalf("short write %d: %v", n, err)
				}
				if _, err := io.ReadFull(reader, got); err != nil || !bytes.Equal(got, payload) {
					t.Fatalf("corrupt stream: %v", err)
				}
				if q.SentPackets != udpMaxWindow || q.Retransmits != uint64(len(dropped)) || elapsed > tc.deadline {
					t.Fatalf("expected only %d lost packets to be retried within %v", len(dropped), tc.deadline)
				}
				if tc.spacing*udpWindow <= tc.rtt {
					return
				}
				if q.Window > udpWindow || q.RTTMillis > (tc.rtt+udpWindow*tc.spacing).Milliseconds() {
					t.Fatal("sender kept filling the queue")
				}
				// Remove the bottleneck on the same stream. A per-write
				// queue estimate must not permanently cap its throughput.
				tc.spacing = 0
				if _, err := writer.Write(payload); err != nil {
					t.Fatal(err)
				}
				if _, err := io.ReadFull(reader, got); err != nil || !bytes.Equal(got, payload) {
					t.Fatalf("corrupt stream after bandwidth returned: %v", err)
				}
				if next := writer.quality(); next.Window <= q.Window || next.RTTMillis >= q.RTTMillis || next.Retransmits != 0 {
					t.Fatalf("queue failed to drain: %+v then %+v", q, next)
				}
			})
		})
	}
}

func TestUDPShortOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer, reader, tx := simulatedStreams(t, 40*time.Millisecond)
		start := time.Now()
		tx.deliver = func(packet []byte) {
			if time.Since(start) >= 450*time.Millisecond {
				reader.handleDatagram(packet)
			}
		}
		payload := bytes.Repeat([]byte("resume"), 8000)
		if n, err := writer.Write(payload); err != nil || n != len(payload) {
			t.Fatalf("write after outage: %d, %v", n, err)
		}
		q := writer.quality()
		t.Logf("450ms outage: elapsed=%v, %+v", time.Since(start), q)
		if !bytes.Equal(reader.incoming.Bytes(), payload) || time.Since(start) >= udpStall || q.Retransmits > 2*udpWindow {
			t.Fatal("failed to resume in order within the stall budget")
		}
	})
}
