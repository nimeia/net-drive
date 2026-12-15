package schedule

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// UDPQuality reports this stream's outbound data only. SentPackets counts
// first transmissions. Retransmits counts additional attempts, including
// retries after a lost acknowledgment.
type UDPQuality struct {
	RTTMillis   int64  `json:"rttMs"`
	RTOMillis   int64  `json:"rtoMs"`
	Window      uint32 `json:"window"`
	SentPackets uint64 `json:"sentPackets"`
	Retransmits uint64 `json:"retransmits"`
}

// The writer can spend several seconds holding writeMu. Publish its latest
// estimates separately so sampling a stalled route never waits for an ACK.
type udpMetrics struct {
	rttMillis atomic.Int64
	rtoMillis atomic.Int64
	window    atomic.Uint32
	sent      atomic.Uint64
	retries   atomic.Uint64
}

func (s *udpStream) quality() UDPQuality {
	return UDPQuality{
		RTTMillis:   s.metrics.rttMillis.Load(),
		RTOMillis:   s.metrics.rtoMillis.Load(),
		Window:      s.metrics.window.Load(),
		SentPackets: s.metrics.sent.Load(),
		Retransmits: s.metrics.retries.Load(),
	}
}

func (s *udpStream) publishEstimates() {
	if s.cc.rtt > 0 {
		s.metrics.rttMillis.Store(max(1, s.cc.rtt.Milliseconds()))
	}
	s.metrics.rtoMillis.Store(s.cc.rto.Milliseconds())
	s.metrics.window.Store(s.cc.window)
}

const (
	udpPayload      = 1000
	udpWindow       = 16
	udpMaxWindow    = 128
	udpReceiveLimit = 256 << 10
	udpInitialRTO   = 300 * time.Millisecond
	udpMinRTO       = 60 * time.Millisecond
	udpMaxRTO       = time.Second
	udpStall        = 3 * time.Second
	udpGapACKs      = 3
	udpFastBurst    = 4
)

// The writer owns these estimates for the lifetime of the route. A new
// caller buffer does not restart slow start or discard recent RTT samples.
type udpCongestion struct {
	window, threshold, credit uint32
	rtt, variation, rto       time.Duration
	peak                      time.Duration
}

func (c *udpCongestion) sample(rtt time.Duration) {
	if c.rtt == 0 {
		c.rtt, c.variation = rtt, rtt/2
	} else {
		delta := rtt - c.rtt
		c.rtt += delta / 8
		c.variation += (delta.Abs() - c.variation) / 4
	}
	// Allow for timer granularity and short scheduling pauses even when a
	// burst of nearly identical ACKs drives the variance estimate to zero.
	margin := max(4*c.variation, c.rtt/4, 20*time.Millisecond)
	// Closely spaced ACKs can erase a delay spike from the moving average
	// before the next late packet arrives. Let the peak decay more slowly.
	c.peak = max(rtt, c.peak-(c.peak-c.rtt)/32)
	c.rto = min(udpMaxRTO, max(udpMinRTO, c.rtt+margin, c.peak+10*time.Millisecond))
}

func (c *udpCongestion) advance() {
	if c.window >= udpMaxWindow {
		return
	}
	c.credit++
	// Once past slow start, add one packet per full window acknowledged.
	if c.window < c.threshold || c.credit >= c.window {
		c.window++
		c.credit = 0
	}
}

func (c *udpCongestion) reduceWindow(fast bool) {
	// Once out of slow start, selective ACKs still show the link is
	// delivering packets. Keep more of the window than on a full timeout.
	if fast && c.threshold < udpMaxWindow {
		c.window = max(2, 2*c.window/3)
	} else {
		c.window = max(2, c.window/2)
	}
	c.threshold, c.credit = c.window, 0
}

// udpStream carries a reliable byte stream on a punched UDP socket.
// Packet and ACK formats remain compatible with single-packet peers.
type udpStream struct {
	conn      net.PacketConn
	peer      net.Addr
	mu        sync.Mutex
	cond      *sync.Cond
	incoming  bytes.Buffer
	expect    uint32
	reordered [udpMaxWindow][]byte
	writeMu   sync.Mutex
	nextSend  uint32
	cc        udpCongestion
	metrics   udpMetrics
	acks      chan uint32
	stopped   chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	readErr   error
}

func newUDPStream(conn net.PacketConn, peer net.Addr) *udpStream {
	stream := newSharedUDPStream(conn, peer)
	stream.done = make(chan struct{})
	go stream.readLoop()
	return stream
}

// A shared stream receives packets from the workspace dispatcher. It never
// reads from, sets deadlines on or closes the underlying socket.
func newSharedUDPStream(conn net.PacketConn, peer net.Addr) *udpStream {
	stream := &udpStream{
		conn: conn, peer: peer,
		acks: make(chan uint32, 4*udpMaxWindow), stopped: make(chan struct{}),
		cc: udpCongestion{window: udpWindow, threshold: udpMaxWindow, rto: udpInitialRTO},
	}
	stream.cond = sync.NewCond(&stream.mu)
	stream.publishEstimates()
	return stream
}

func (s *udpStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.incoming.Len() == 0 && s.readErr == nil {
		s.cond.Wait()
	}
	if s.incoming.Len() == 0 {
		if s.readErr == io.EOF || errors.Is(s.readErr, net.ErrClosed) {
			return 0, io.EOF
		}
		return 0, s.readErr
	}
	n, err := s.incoming.Read(p)
	// Reuse a normal splice read's storage. A slow reader can build up a
	// full receive window, which should not stay pinned on an idle mount.
	if s.incoming.Len() == 0 && s.incoming.Cap() > relayBufferSize {
		s.incoming = bytes.Buffer{}
	}
	return n, err
}

func (s *udpStream) Write(p []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	type flight struct {
		payload []byte
		sent    time.Time
		acked   bool
		retried bool
	}
	// Write owns p until all its packets are acknowledged. Refer back to
	// those bytes when retrying, using one scratch packet per call.
	var window [udpMaxWindow]flight
	var packet [7 + udpPayload]byte
	packet[0] = 'D'
	send := func(seq uint32, slot *flight) error {
		binary.BigEndian.PutUint32(packet[1:], seq)
		binary.BigEndian.PutUint16(packet[5:], uint16(len(slot.payload)))
		copy(packet[7:], slot.payload)
		slot.sent = time.Now()
		if _, err := s.conn.WriteTo(packet[:7+len(slot.payload)], s.peer); err != nil {
			s.finish(err)
			return err
		}
		if slot.retried {
			s.metrics.retries.Add(1)
		} else {
			s.metrics.sent.Add(1)
		}
		return nil
	}

	base := s.nextSend
	var lossBase, recoveryEnd uint32
	recovering := false
	var bestRTT time.Duration
	limited := false
	var repairAt time.Time
	selective := 0 // distinct ACKs still ahead of the first gap
	written := 0
	progress := time.Now()
	stall := progress.Add(udpStall)
	retry := time.NewTimer(udpStall)
	defer retry.Stop()
	for len(p) > 0 || base != s.nextSend {
		for len(p) > 0 && s.nextSend-base < s.cc.window {
			select {
			case <-s.stopped:
				return written, io.ErrClosedPipe
			default:
			}
			n := min(len(p), udpPayload)
			seq := s.nextSend
			slot := &window[seq%udpMaxWindow]
			*slot = flight{payload: p[:n]}
			if err := send(seq, slot); err != nil {
				return written, err
			}
			p = p[n:]
			s.nextSend++
		}
		// Share one timer between selective repair, the oldest unacknowledged
		// packet's normal timeout, and the hard stall deadline.
		due := window[base%udpMaxWindow].sent.Add(s.cc.rto)
		// On a narrow link, a burst can take longer than the maximum RTO
		// to drain. Give the next ACK a bounded chance to arrive while the
		// contiguous prefix is still growing. Gaps can still be repaired early.
		if earliest := progress.Add(min(100*time.Millisecond, s.cc.rto/2)); due.Before(earliest) {
			due = earliest
		}
		fast := !repairAt.IsZero() && repairAt.Before(due)
		if fast {
			due = repairAt
		}
		retry.Reset(min(time.Until(due), time.Until(stall)))
		select {
		case seq := <-s.acks:
			if seq-base >= s.nextSend-base {
				continue
			}
			slot := &window[seq%udpMaxWindow]
			if slot.acked {
				continue
			}
			slot.acked = true
			selective++
			// Karn's rule: a retransmitted packet has ambiguous ACK timing.
			if !slot.retried {
				rtt := time.Since(slot.sent)
				s.cc.sample(rtt)
				if bestRTT == 0 || rtt < bestRTT {
					bestRTT = rtt
				}
				// A steadily inflating RTT during this write means packets
				// are queuing even without losses. Cut once per write and
				// resume growth on the next one, with a fresh path baseline.
				limit := bestRTT + max(bestRTT, 40*time.Millisecond)
				if !limited && !recovering && rtt > limit && s.cc.rtt > limit && s.cc.window > udpWindow {
					s.cc.reduceWindow(false)
					limited = true
				}
			}
			// Only an acknowledged contiguous prefix can be returned to the
			// caller. Unsigned differences also cover uint32 sequence rollover.
			if seq == base {
				repairAt = time.Time{}
				progress = time.Now()
				stall = progress.Add(udpStall)
			}
			for base != s.nextSend && window[base%udpMaxWindow].acked {
				entry := &window[base%udpMaxWindow]
				written += len(entry.payload)
				if !recovering && !limited && !entry.retried {
					s.cc.advance()
				}
				base++
				selective--
				if base == recoveryEnd {
					recovering = false
				}
			}
			// Give reordered packets time to catch up before treating a gap
			// as loss. Any forward progress restarts this grace period.
			if !recovering && selective >= udpGapACKs && repairAt.IsZero() {
				grace := min(40*time.Millisecond, max(8*time.Millisecond, s.cc.rtt/4))
				repairAt = time.Now().Add(grace)
			}
			s.publishEstimates()
		case <-retry.C:
			now := time.Now()
			if !now.Before(stall) {
				err := errors.New("udp stream ack timeout")
				s.finish(err)
				return written, err
			}
			timeout := s.cc.rto
			// Reduce the window once per flight. Only a real timeout backs
			// off the timer. During a prolonged stall probe just the first gap.
			stalled := recovering && lossBase == base
			if !fast && (!recovering || stalled) {
				s.cc.rto = min(udpMaxRTO, 2*s.cc.rto)
			}
			if !recovering {
				s.cc.reduceWindow(fast)
				recoveryEnd = s.nextSend
				recovering = true
			}
			repairAt = time.Time{}
			lossBase = base
			s.publishEstimates()
			// Retain the original sequence numbers. Spare the packets with
			// selective ACKs. Coalesce adjacent losses sent a few milliseconds
			// apart so a burst does not cost one timeout per missing packet.
			retryAfter := timeout - min(10*time.Millisecond, timeout/8)
			remaining := s.cc.window
			later := selective
			if fast {
				remaining = min(remaining, udpFastBurst)
			} else if stalled {
				remaining = 1
			}
			for seq := base; seq != s.nextSend && remaining > 0; seq++ {
				slot := &window[seq%udpMaxWindow]
				if slot.acked {
					later--
					continue
				}
				if fast && later < udpGapACKs {
					break
				}
				if !fast && now.Sub(slot.sent) < retryAfter {
					continue
				}
				slot.retried = true
				if err := send(seq, slot); err != nil {
					return written, err
				}
				remaining--
			}
		case <-s.stopped:
			return written, io.ErrClosedPipe
		}
	}
	return written, nil
}

func (s *udpStream) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.finish(io.EOF)
		// Best-effort end-of-stream. The idle deadline covers lost closes.
		sendFinish(s.conn, s.peer)
		if s.done != nil {
			err = s.conn.Close()
			<-s.done
		}
	})
	return err
}

func sendFinish(conn net.PacketConn, peer net.Addr) {
	_, _ = conn.WriteTo([]byte{'F', 0, 0, 0, 0}, peer)
}

func (s *udpStream) readLoop() {
	defer close(s.done)
	buf := make([]byte, 2048)
	peer := s.peer.String()
	idle := time.Now().Add(udpIdleTimeout)
	for {
		s.mu.Lock()
		if s.readErr != nil {
			s.mu.Unlock()
			return
		}
		_ = s.conn.SetReadDeadline(idle)
		s.mu.Unlock()
		n, addr, err := s.conn.ReadFrom(buf)
		if err != nil {
			s.finish(err)
			return
		}
		if addr.String() != peer {
			continue
		}
		idle = time.Now().Add(udpIdleTimeout)
		s.handleDatagram(buf[:n])
	}
}

// The caller has matched the source address and may reuse its receive buffer
// immediately after this call.
func (s *udpStream) handleDatagram(packet []byte) {
	if len(packet) < 5 {
		return
	}
	seq := binary.BigEndian.Uint32(packet[1:5])
	switch packet[0] {
	case 'F':
		s.finish(io.EOF)
	case 'A':
		// Never block the reader on a late or duplicate ACK.
		select {
		case s.acks <- seq:
		default:
		}
	case 'D':
		if len(packet) < 7 {
			return
		}
		length := int(binary.BigEndian.Uint16(packet[5:7]))
		if length == 0 || length > udpPayload || 7+length != len(packet) {
			return
		}
		s.acceptData(seq, packet[7:])
	}
}

func (s *udpStream) acceptData(seq uint32, payload []byte) {
	s.mu.Lock()
	if s.readErr != nil {
		s.mu.Unlock()
		return
	}
	distance := seq - s.expect
	shouldAck := true
	switch {
	case int32(distance) < 0:
		// Duplicate of an already delivered packet, possibly a lost ACK.
	case distance == 0 && s.incoming.Len()+len(payload) <= udpReceiveLimit:
		s.incoming.Write(payload)
		s.expect++
		for s.reordered[s.expect%udpMaxWindow] != nil {
			i := s.expect % udpMaxWindow
			s.incoming.Write(s.reordered[i])
			s.reordered[i] = nil
			s.expect++
		}
		s.cond.Broadcast()
	case distance > 0 && distance < udpMaxWindow && s.incoming.Len()+(int(distance)+1)*udpPayload <= udpReceiveLimit:
		// Reserve space for every earlier missing packet. Retain a copy
		// because readLoop reuses its datagram buffer after returning.
		i := seq % udpMaxWindow
		if s.reordered[i] == nil {
			s.reordered[i] = append([]byte(nil), payload...)
		}
	default:
		// Withhold the ACK until the consumer frees receive capacity.
		shouldAck = false
	}
	s.mu.Unlock()
	if shouldAck {
		s.sendAck(seq)
	}
}

func (s *udpStream) sendAck(seq uint32) {
	packet := make([]byte, 5)
	packet[0] = 'A'
	binary.BigEndian.PutUint32(packet[1:], seq)
	_, _ = s.conn.WriteTo(packet, s.peer)
}

func (s *udpStream) finish(err error) {
	if err == nil {
		err = io.EOF
	}
	s.mu.Lock()
	if s.readErr == nil {
		s.readErr = err
		close(s.stopped)
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}
