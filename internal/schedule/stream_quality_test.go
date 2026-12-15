package schedule

import (
	"bytes"
	"encoding/binary"
	"testing"
	"testing/synctest"
	"time"
)

func TestUDPFastRepairOfBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const delay = 20 * time.Millisecond
		writer, reader, tx := simulatedStreams(t, delay)
		// The three missing sequence numbers straddle the wrap point.
		startSeq := ^uint32(0) - 1
		writer.nextSend, reader.expect = startSeq, startSeq
		var attempts [udpWindow]int
		tx.deliver = func(p []byte) {
			if p[0] == 'D' {
				index := binary.BigEndian.Uint32(p[1:]) - startSeq
				attempts[index]++
				if index < 3 && attempts[index] == 1 {
					return
				}
			}
			reader.handleDatagram(p)
		}
		start := time.Now()
		payload := bytes.Repeat([]byte("x"), udpWindow*udpPayload)
		if n, err := writer.Write(payload); err != nil || n != len(payload) || !bytes.Equal(reader.incoming.Bytes(), payload) {
			t.Fatalf("write=%d error=%v received=%d", n, err, reader.incoming.Len())
		}
		elapsed := time.Since(start)
		q := writer.quality()
		t.Logf("20ms ACK delay, three contiguous losses: %v, %+v", elapsed, q)
		if elapsed >= udpMinRTO || q.RTTMillis != delay.Milliseconds() || q.Window != udpWindow/2 || q.SentPackets != udpWindow || q.Retransmits != 3 {
			t.Fatalf("burst recovery took %v with %+v", elapsed, q)
		}
	})
}

func TestUDPFastRepairRequiresDistinctACKsAndGrace(t *testing.T) {
	for _, tc := range []struct {
		name    string
		packets int
		lateBy  time.Duration
	}{
		{"only two distinct successors", 3, 30 * time.Millisecond},
		{"reordered inside grace", udpWindow, 5 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				writer, reader, tx := simulatedStreams(t, 0)
				tx.deliver = func(p []byte) {
					if p[0] != 'D' {
						reader.handleDatagram(p)
						return
					}
					if binary.BigEndian.Uint32(p[1:]) == 0 {
						first := bytes.Clone(p)
						time.AfterFunc(tc.lateBy, func() { reader.handleDatagram(first) })
						return
					}
					for range 8 {
						reader.handleDatagram(p)
					}
				}
				payload := bytes.Repeat([]byte("x"), tc.packets*udpPayload)
				if _, err := writer.Write(payload); err != nil || !bytes.Equal(reader.incoming.Bytes(), payload) {
					t.Fatalf("data reordered incorrectly: %v", err)
				}
				if q := writer.quality(); q.SentPackets != uint64(tc.packets) || q.Retransmits != 0 || q.Window != udpWindow+uint32(tc.packets) {
					t.Fatalf("duplicates affected the sender: %+v", q)
				}
			})
		})
	}
}

func TestUDPFastRepairIsBoundedPerFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer, reader, tx := simulatedStreams(t, 0)
		const lost = udpFastBurst + 2
		var dropped [lost]bool
		tx.deliver = func(p []byte) {
			if p[0] == 'D' {
				seq := binary.BigEndian.Uint32(p[1:])
				if seq < lost && !dropped[seq] {
					dropped[seq] = true
					return
				}
			}
			reader.handleDatagram(p)
		}
		payload := bytes.Repeat([]byte("y"), udpWindow*udpPayload)
		done := make(chan error, 1)
		go func() { _, err := writer.Write(payload); done <- err }()
		time.Sleep(udpMinRTO / 2)
		if q := writer.quality(); q.Retransmits != udpFastBurst || q.Window != udpWindow/2 {
			t.Fatalf("unbounded fast retry: %+v", q)
		}
		if err := <-done; err != nil || !bytes.Equal(reader.incoming.Bytes(), payload) {
			t.Fatalf("failed to finish long burst: %v", err)
		}
		if q := writer.quality(); q.Retransmits != lost || q.Window != udpWindow/2 || q.SentPackets != udpWindow {
			t.Fatalf("multiple congestion events for one burst: %+v", q)
		}
	})
}

func TestUDPQualityDuringWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const delay = 80 * time.Millisecond
		writer, reader, _ := simulatedStreams(t, delay)
		done := make(chan error, 1)
		go func() { _, err := writer.Write(make([]byte, 2*udpPayload*udpWindow)); done <- err }()
		// All other goroutines are waiting on virtual timers or ACKs. Reading
		// the estimate must not block until the writer releases writeMu.
		synctest.Wait()
		start := time.Now()
		q := writer.quality()
		if !time.Now().Equal(start) || q.Window != udpWindow || q.SentPackets != udpWindow || q.RTTMillis != 0 || q.RTOMillis != udpInitialRTO.Milliseconds() {
			t.Fatalf("bad initial snapshot %+v", q)
		}
		time.Sleep(delay + time.Millisecond)
		q = writer.quality()
		if q.SentPackets != 2*udpWindow || q.Window != 2*udpWindow || q.RTTMillis != delay.Milliseconds() || q.RTOMillis <= q.RTTMillis || q.Retransmits != 0 {
			t.Fatalf("bad in-flight snapshot %+v", q)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		_ = writer.Close()
		if writer.quality().SentPackets != 2*udpWindow || reader.quality().SentPackets != 0 {
			t.Fatal("FIN or ACK counted as a data packet")
		}
	})
}
