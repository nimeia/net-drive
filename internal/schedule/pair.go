package schedule

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const (
	defaultPunchTimeout = 400 * time.Millisecond
	defaultProbeTimeout = 200 * time.Millisecond
	tcpHeadStart        = 20 * time.Millisecond
)

// JoinConfig is the shipped registration and attach path.
// A nil AdvertiseTCP list advertises the bridge's listening address.
// A nil AdvertiseUDP list uses the scheduler-facing socket and its observed
// mapping. Explicit lists override discovery. An empty list disables a path.
type JoinConfig struct {
	SchedAddr    string
	WorkspaceID  string
	Credential   string
	BridgeAddr   string
	AdvertiseTCP []string
	AdvertiseUDP []string
	PunchTimeout time.Duration
	ProbeTimeout time.Duration
	Meter        *Service
}

// Endpoint is the local host:port presented to the mount process, or the
// workspace registration kept open until Close.
type Endpoint struct {
	Addr   string
	Ticket string
	Path   string
	Close  func() error
	done   chan struct{}
	routes *routeState
}

// Done closes when the endpoint stops.
func (e *Endpoint) Done() <-chan struct{} {
	if e == nil || e.done == nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return e.done
}

func (cfg JoinConfig) withDefaults() JoinConfig {
	if cfg.PunchTimeout <= 0 {
		cfg.PunchTimeout = defaultPunchTimeout
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = defaultProbeTimeout
	}
	return cfg
}

func listed(explicit []string, fallback string) []string {
	if explicit == nil {
		if fallback == "" {
			return nil
		}
		return []string{fallback}
	}
	out := make([]string, 0, len(explicit))
	for _, item := range explicit {
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

// ServeWorkspace registers with the scheduling service and bridges each
// attached client to BridgeAddr. The mount token is not this credential.
func ServeWorkspace(ctx context.Context, cfg JoinConfig) (*Endpoint, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg = cfg.withDefaults()
	if cfg.SchedAddr == "" || cfg.WorkspaceID == "" || cfg.Credential == "" {
		return nil, errors.New("workspace registration requires scheduler address, workspace id, and credential")
	}
	if cfg.BridgeAddr == "" {
		return nil, errors.New("bridge address is required")
	}
	ctrl, err := dialScheduler(ctx, cfg.SchedAddr)
	if err != nil {
		return nil, err
	}
	punch, udp := openPunchSocket(ctrl, cfg.AdvertiseUDP)
	reader := bufio.NewReader(ctrl)
	resp, err := controlExchange(ctx, ctrl, reader, message{
		Op:          opRegister,
		Confirm:     true,
		Discover:    cfg.AdvertiseUDP == nil && punch != nil,
		WorkspaceID: cfg.WorkspaceID,
		Credential:  cfg.Credential,
		TCP:         listed(cfg.AdvertiseTCP, defaultTCPCandidate(cfg.BridgeAddr, ctrl)),
		UDP:         udp,
	}, punch)
	if err != nil || !resp.OK || resp.State != stateOnline || resp.WorkspaceID != cfg.WorkspaceID {
		_ = ctrl.Close()
		if punch != nil {
			_ = punch.Close()
		}
		if err != nil {
			return nil, err
		}
		if resp.Error == "" {
			resp.Error = "registration rejected"
		}
		return nil, errors.New(resp.Error)
	}

	runCtx, cancel := context.WithCancel(ctx)
	side := &workspaceSide{
		ctx:     runCtx,
		cfg:     cfg,
		ctrl:    ctrl,
		reader:  reader,
		udp:     newWorkspaceUDP(punch),
		confirm: resp.Confirm,
		waiters: map[string]*peerWaiter{},
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	context.AfterFunc(runCtx, side.cleanup)
	go side.readLoop()
	endpoint := &Endpoint{
		done: side.done,
		Close: func() error {
			side.cleanup()
			<-side.done
			return nil
		},
	}
	return endpoint, nil
}

type workspaceSide struct {
	ctx     context.Context
	cfg     JoinConfig
	ctrl    net.Conn
	writeMu sync.Mutex
	confirm bool
	reader  *bufio.Reader
	udp     *workspaceUDP
	mu      sync.Mutex
	waiters map[string]*peerWaiter
	cancel  context.CancelFunc
	once    sync.Once
	done    chan struct{}
}

func (w *workspaceSide) cleanup() {
	w.once.Do(func() {
		w.cancel()
		_ = w.ctrl.Close()
	})
}

func (w *workspaceSide) write(msg message) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	_ = w.ctrl.SetWriteDeadline(time.Now().Add(readyTimeout))
	return writeMsg(w.ctrl, msg)
}

func (w *workspaceSide) readLoop() {
	var workers sync.WaitGroup
	defer func() {
		w.cleanup()
		// Let a stream signal EOF before releasing its shared UDP socket.
		workers.Wait()
		if w.udp != nil {
			w.udp.close()
		}
		close(w.done)
	}()
	for {
		if w.ctx.Err() != nil {
			return
		}
		_ = w.ctrl.SetReadDeadline(time.Now().Add(registrationTimeout))
		msg, err := readMsg(w.reader)
		if err != nil {
			return
		}
		switch msg.Op {
		case opHeartbeat:
			if w.confirm && w.write(message{Op: opHeartbeat}) != nil {
				return
			}
		case opDiscover:
			if w.udp != nil {
				sendObservation(w.udp.conn, w.ctrl, msg.Nonce)
			}
		case opPeer:
			// Install the waiter synchronously before reading the next decision.
			wait := w.registerWait(msg.Ticket)
			workers.Go(func() { w.handlePeer(msg, wait) })
		case opDecide, opCancel:
			w.deliver(msg)
		}
	}
}

type peerWaiter struct {
	ctx      context.Context
	cancel   context.CancelFunc
	decision chan message
}

func (w *workspaceSide) registerWait(ticket string) *peerWaiter {
	ctx, cancel := context.WithCancel(w.ctx)
	wait := &peerWaiter{ctx: ctx, cancel: cancel, decision: make(chan message, 1)}
	w.mu.Lock()
	w.waiters[ticket] = wait
	w.mu.Unlock()
	return wait
}

func (w *workspaceSide) deliver(msg message) {
	w.mu.Lock()
	wait := w.waiters[msg.Ticket]
	w.mu.Unlock()
	if wait == nil {
		return
	}
	select {
	case wait.decision <- msg:
		if msg.Via != "udp" {
			// Stop sending invitations when another path wins.
			wait.cancel()
		}
	default:
	}
}

func (w *workspaceSide) handlePeer(msg message, wait *peerWaiter) {
	expired := time.After(attachTimeout)
	var stream *udpStream
	if w.udp != nil && len(msg.UDP) > 0 {
		ticket := ""
		if msg.Confirm {
			ticket = msg.Ticket
		}
		stream = w.udp.punch(wait.ctx, msg.UDP, w.cfg.PunchTimeout, ticket)
	}
	wait.cancel()
	var decision message
	select {
	case decision = <-wait.decision:
	case <-expired:
	case <-w.ctx.Done():
	}
	w.mu.Lock()
	delete(w.waiters, msg.Ticket)
	w.mu.Unlock()
	if stream != nil {
		if decision.Via == "udp" {
			defer w.udp.release(stream)
		} else {
			w.udp.release(stream)
		}
	}
	if decision.Op != opDecide || w.ctx.Err() != nil {
		return
	}
	if decision.Via == "tcp" {
		return
	}
	ready := func(reason string) error {
		if !msg.Confirm {
			return nil
		}
		return w.write(message{Op: opReady, Ticket: msg.Ticket, Via: decision.Via, OK: reason == "", Error: reason})
	}
	if decision.Via == "udp" && stream == nil {
		_ = ready("UDP path not confirmed")
		return
	}
	setup, cancel := context.WithTimeout(w.ctx, readyTimeout)
	defer cancel()
	serverConn, err := (&net.Dialer{}).DialContext(setup, "tcp", w.cfg.BridgeAddr)
	if err != nil {
		_ = ready("workspace bridge unavailable")
		return
	}
	defer serverConn.Close()
	var upstream io.ReadWriteCloser
	if decision.Via == "udp" {
		upstream = stream
	} else {
		upstream, err = redeem(setup, w.cfg.SchedAddr, msg.Ticket, "workspace")
		if err != nil {
			_ = ready("workspace relay unavailable")
			return
		}
	}
	cancel()
	if err := ready(""); err != nil {
		_ = upstream.Close()
		return
	}
	spliceContext(w.ctx, upstream, serverConn, nil, nil, nil)
}

// OpenLocalEndpoint attaches to a registered workspace and listens on
// 127.0.0.1:0. The mount process dials that host:port. The relay credential
// is not sent.
func OpenLocalEndpoint(ctx context.Context, cfg JoinConfig) (*Endpoint, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg = cfg.withDefaults()
	if cfg.SchedAddr == "" || cfg.WorkspaceID == "" {
		return nil, errors.New("scheduler address and workspace id are required")
	}
	routes := &routeState{}
	first, err := routes.attach(ctx, cfg)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = first.conn.Close()
		return nil, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		stop := context.AfterFunc(runCtx, func() { _ = ln.Close() })
		defer stop()
		defer ln.Close()
		routes.acceptLocal(runCtx, ln, cfg, first)
	}()
	return &Endpoint{
		Addr:   ln.Addr().String(),
		Ticket: first.ticket,
		Path:   first.path,
		routes: routes,
		done:   done,
		Close: func() error {
			cancel()
			<-done
			return nil
		},
	}, nil
}

// Each local connection needs a fresh attach decision and a single-use route.
// Endpoint.Ticket and Endpoint.Path describe the initial route.
type route struct {
	ticket  string
	path    string
	via     string
	setup   time.Duration
	retryAt time.Time
	missed  bool
	conn    io.ReadWriteCloser
}

func (m *routeState) attach(ctx context.Context, cfg JoinConfig) (*route, error) {
	start := time.Now()
	setup, cancel := context.WithTimeout(ctx, attachTimeout)
	defer cancel()
	plan := m.plan()
	r, err := tryRoute(setup, cfg, plan.relayOnly)
	if err != nil {
		m.failedSetup(plan, time.Since(start), err)
		return nil, err
	}
	r.setup = time.Since(start)
	m.selected(r, plan)
	return r, nil
}

// A failed direct decision spends its ticket. Start a separate relay-only
// attach within the original deadline, before exposing any mount bytes.
func tryRoute(ctx context.Context, cfg JoinConfig, relayOnly bool) (*route, error) {
	ctrl, err := dialScheduler(ctx, cfg.SchedAddr)
	if err != nil {
		return nil, err
	}
	if relayOnly {
		cfg.AdvertiseUDP = []string{}
	}
	punch, udp := openPunchSocket(ctrl, cfg.AdvertiseUDP)
	defer func() {
		if punch != nil {
			_ = punch.Close()
		}
	}()

	reader := bufio.NewReader(ctrl)
	resp, err := controlExchange(ctx, ctrl, reader, message{
		Op:          opAttach,
		Confirm:     true,
		Discover:    cfg.AdvertiseUDP == nil && punch != nil,
		WorkspaceID: cfg.WorkspaceID,
		TCP:         listed(cfg.AdvertiseTCP, ""),
		UDP:         udp,
	}, punch)
	_ = ctrl.Close()
	if err != nil {
		return nil, err
	}
	if !resp.OK || resp.Ticket == "" {
		if resp.Error == "" {
			resp.Error = "attach failed"
		}
		return nil, errors.New(resp.Error)
	}

	var routable []string
	var direct net.Conn
	var punchAddr net.Addr
	if !relayOnly {
		tcpProbe := func() ([]string, net.Conn) {
			return probeTCP(ctx, resp.TCP, cfg.ProbeTimeout)
		}
		udpProbe := func(probeCtx context.Context) net.Addr {
			ticket := ""
			if resp.Confirm {
				ticket = resp.Ticket
			}
			addr, _ := punchPeer(probeCtx, punch, resp.UDP, cfg.PunchTimeout, ticket)
			return addr
		}
		canPunch := punch != nil && len(resp.UDP) > 0
		if resp.Confirm && canPunch && len(resp.TCP) > 0 {
			routable, direct, punchAddr = probeBoth(ctx, tcpProbe, udpProbe)
		} else {
			// Legacy probes are untagged. Never start one speculatively.
			routable, direct = tcpProbe()
			if direct == nil && canPunch {
				punchAddr = udpProbe(ctx)
			}
		}
	}
	choice := ChoosePath(Observation{Routable: routable, PunchOK: punchAddr != nil})
	if err := sendDecide(ctx, cfg.SchedAddr, resp.Ticket, choice); err != nil {
		if direct != nil {
			_ = direct.Close()
		}
		if punchAddr != nil {
			// A late readiness reply may have left a workspace stream
			// waiting for its first byte on the shared socket.
			sendFinish(punch, punchAddr)
			_ = punch.Close()
			punch = nil
		}
		if choice.Via == "peer" && ctx.Err() == nil {
			fallback, err := tryRoute(ctx, cfg, true)
			if fallback != nil {
				fallback.missed = true
			}
			return fallback, err
		}
		return nil, err
	}

	r := &route{ticket: resp.Ticket, path: choice.Via, via: choice.Kind}
	r.missed = choice.Via == "relay" && !relayOnly && (len(resp.TCP) > 0 || len(resp.UDP) > 0)
	switch choice.Kind {
	case "udp":
		r.conn = newUDPStream(punch, punchAddr)
		punch = nil // ownership transferred to the stream
	case "tcp":
		r.conn = direct
	default:
		r.conn, err = redeem(ctx, cfg.SchedAddr, resp.Ticket, "client")
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

func sendDecide(ctx context.Context, schedAddr, ticket string, choice Choice) error {
	conn, err := dialScheduler(ctx, schedAddr)
	if err != nil {
		return err
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	msg := message{Op: opDecide, Ticket: ticket, Path: choice.Via, Via: choice.Kind, Addr: choice.Addr}
	resp, err := controlExchange(ctx, conn, reader, msg, nil)
	if err != nil {
		return err
	}
	if !resp.OK {
		if resp.Error == "" {
			resp.Error = "decide failed"
		}
		return errors.New(resp.Error)
	}
	return nil
}

func redeem(ctx context.Context, schedAddr, ticket, role string) (net.Conn, error) {
	conn, err := dialScheduler(ctx, schedAddr)
	if err != nil {
		return nil, err
	}
	reader := bufio.NewReader(conn)
	resp, err := controlExchange(ctx, conn, reader, message{Op: opRedeem, Ticket: ticket, Role: role}, nil)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !resp.OK {
		_ = conn.Close()
		if resp.Error == "" {
			resp.Error = "redeem failed"
		}
		return nil, errors.New(resp.Error)
	}
	_ = conn.SetDeadline(time.Time{})
	return prefixConn{Conn: conn, reader: reader}, nil
}

// The workspace's punch window is already running. Give a quick LAN dial
// priority, but overlap a slow TCP probe with the ticketed UDP handshake.
// Only the winning connection can carry mount bytes.
func probeBoth(ctx context.Context, tcp func() ([]string, net.Conn), udp func(context.Context) net.Addr) ([]string, net.Conn, net.Addr) {
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan net.Addr, 1)
	start := time.AfterFunc(tcpHeadStart, func() { result <- udp(probeCtx) })
	routable, direct := tcp()
	if direct != nil || ctx.Err() != nil {
		cancel()
		if !start.Stop() {
			<-result // finish all reads and deadline changes before closing the socket
		}
		return routable, direct, nil
	}
	if start.Stop() {
		// TCP failed before the head start elapsed. Start UDP immediately.
		return nil, nil, udp(ctx)
	}
	return nil, nil, <-result
}

func probeTCP(ctx context.Context, addrs []string, timeout time.Duration) ([]string, net.Conn) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for _, addr := range addrs {
		if ctx.Err() != nil {
			break
		}
		if addr == "" {
			continue
		}
		dialer := net.Dialer{Timeout: timeout}
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			continue
		}
		// Reuse the successful dial for the data stream.
		return []string{addr}, conn
	}
	return nil, nil
}

func (m *routeState) acceptLocal(ctx context.Context, ln net.Listener, cfg JoinConfig, first *route) {
	var active sync.WaitGroup
	defer active.Wait()
	for {
		local, err := ln.Accept()
		if err != nil {
			if first != nil {
				_ = first.conn.Close()
			}
			return
		}
		upstream := first
		first = nil
		active.Go(func() {
			defer local.Close()
			if upstream == nil {
				next, err := m.attach(ctx, cfg)
				if err != nil {
					return
				}
				upstream = next
			}
			m.start(upstream)
			defer m.stop(upstream)
			udp, _ := upstream.conn.(*udpStream)
			var samples retrySamples
			upload := func(n int) {
				m.transferred(int64(n), 0)
				if upstream.path == "peer" {
					cfg.Meter.addPeer(n)
				}
				if udp != nil {
					m.observe(&samples, udp)
				}
			}
			download := func(n int) {
				m.transferred(0, int64(n))
				if upstream.path == "peer" {
					cfg.Meter.addPeer(n)
				}
			}
			// A decision applies only to future connections. Never replay a
			// mount write or tear down a working stream because of a sample.
			spliceContext(ctx, local, upstream.conn, upload, download, func() {
				if ctx.Err() == nil {
					m.failed(upstream)
				}
			})
		})
	}
}
