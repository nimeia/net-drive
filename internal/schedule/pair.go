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
)

// JoinConfig is the shipped registration and attach path.
// A nil AdvertiseTCP list advertises BridgeAddr. A nil AdvertiseUDP list
// advertises the local punch socket. A non-nil list, including a dead
// address, is sent as-is so tests can force the relay without skipping punch.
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
	punch, err := listenPunchSocket()
	if err != nil {
		return nil, err
	}
	ctrl, err := dialScheduler(ctx, cfg.SchedAddr)
	if err != nil {
		_ = punch.Close()
		return nil, err
	}
	reader := bufio.NewReader(ctrl)
	if err := writeMsg(ctrl, message{
		Op:          opRegister,
		WorkspaceID: cfg.WorkspaceID,
		Credential:  cfg.Credential,
		TCP:         listed(cfg.AdvertiseTCP, cfg.BridgeAddr),
		UDP:         listed(cfg.AdvertiseUDP, punch.LocalAddr().String()),
	}); err != nil {
		_ = ctrl.Close()
		_ = punch.Close()
		return nil, err
	}
	resp, err := readMsg(reader)
	if err != nil {
		_ = ctrl.Close()
		_ = punch.Close()
		return nil, err
	}
	if !resp.OK || resp.State != stateOnline || resp.WorkspaceID != cfg.WorkspaceID {
		_ = ctrl.Close()
		_ = punch.Close()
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
		punch:   punch,
		waiters: map[string]chan message{},
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	context.AfterFunc(runCtx, side.cleanup)
	go side.readLoop()
	endpoint := &Endpoint{
		done: side.done,
		Close: func() error {
			cancel()
			side.cleanup()
			return nil
		},
	}
	return endpoint, nil
}

type workspaceSide struct {
	ctx     context.Context
	cfg     JoinConfig
	ctrl    net.Conn
	reader  *bufio.Reader
	punch   *net.UDPConn
	punchMu sync.Mutex
	mu      sync.Mutex
	waiters map[string]chan message
	cancel  context.CancelFunc
	once    sync.Once
	done    chan struct{}
}

func (w *workspaceSide) cleanup() {
	w.once.Do(func() {
		w.cancel()
		_ = w.ctrl.Close()
		if w.punch != nil {
			_ = w.punch.Close()
		}
		close(w.done)
	})
}

func (w *workspaceSide) readLoop() {
	defer w.cleanup()
	for {
		if w.ctx.Err() != nil {
			return
		}
		_ = w.ctrl.SetReadDeadline(time.Now().Add(30 * time.Second))
		msg, err := readMsg(w.reader)
		if err != nil {
			return
		}
		switch msg.Op {
		case opPeer:
			// Install the waiter synchronously before reading the next decision.
			go w.handlePeer(msg, w.registerWait(msg.Ticket))
		case opDecide:
			w.deliver(msg)
		}
	}
}

func (w *workspaceSide) registerWait(ticket string) chan message {
	ch := make(chan message, 1)
	w.mu.Lock()
	w.waiters[ticket] = ch
	w.mu.Unlock()
	return ch
}

func (w *workspaceSide) deliver(msg message) {
	w.mu.Lock()
	ch := w.waiters[msg.Ticket]
	w.mu.Unlock()
	select {
	case ch <- msg:
	default:
	}
}

func (w *workspaceSide) handlePeer(msg message, decisionCh <-chan message) {
	defer func() {
		w.mu.Lock()
		delete(w.waiters, msg.Ticket)
		w.mu.Unlock()
	}()
	var punchAddr net.Addr
	punchOK := false
	// A busy punch socket cannot negotiate another stream. Other clients
	// can still choose TCP or relay without disturbing the active reader.
	ownsPunch := len(msg.UDP) > 0 && w.punchMu.TryLock()
	if ownsPunch {
		defer func() {
			if ownsPunch {
				w.punchMu.Unlock()
			}
		}()
		punchAddr, punchOK = AttemptPunch(w.punch, msg.UDP, w.cfg.PunchTimeout)
	}
	var decision message
	select {
	case decision = <-decisionCh:
	case <-time.After(w.cfg.PunchTimeout + w.cfg.ProbeTimeout + time.Second):
		return
	case <-w.ctx.Done():
		return
	}
	if decision.Via != "udp" && ownsPunch {
		w.punchMu.Unlock()
		ownsPunch = false
	}
	switch decision.Via {
	case "tcp":
		return
	case "udp":
		if !punchOK || punchAddr == nil {
			return
		}
		serverConn, err := net.DialTimeout("tcp", w.cfg.BridgeAddr, 3*time.Second)
		if err != nil {
			return
		}
		spliceContext(w.ctx, startUDPStream(w.punch, punchAddr, true), serverConn, nil)
	default:
		serverConn, err := net.DialTimeout("tcp", w.cfg.BridgeAddr, 3*time.Second)
		if err != nil {
			return
		}
		relayConn, err := redeem(w.ctx, w.cfg.SchedAddr, msg.Ticket, "workspace")
		if err != nil {
			_ = serverConn.Close()
			return
		}
		spliceContext(w.ctx, relayConn, serverConn, nil)
	}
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
	first, err := attachRoute(ctx, cfg)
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
		acceptLocal(runCtx, ln, cfg, first)
	}()
	return &Endpoint{
		Addr:   ln.Addr().String(),
		Ticket: first.ticket,
		Path:   first.path,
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
	ticket string
	path   string
	conn   io.ReadWriteCloser
}

func attachRoute(ctx context.Context, cfg JoinConfig) (*route, error) {
	punch, err := listenPunchSocket()
	if err != nil {
		return nil, err
	}
	closePunch := true
	defer func() {
		if closePunch {
			_ = punch.Close()
		}
	}()

	ctrl, err := dialScheduler(ctx, cfg.SchedAddr)
	if err != nil {
		return nil, err
	}
	reader := bufio.NewReader(ctrl)
	if err := writeMsg(ctrl, message{
		Op:          opAttach,
		WorkspaceID: cfg.WorkspaceID,
		TCP:         listed(cfg.AdvertiseTCP, ""),
		UDP:         listed(cfg.AdvertiseUDP, punch.LocalAddr().String()),
	}); err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	resp, err := readMsg(reader)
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

	routable, direct := probeTCP(ctx, resp.TCP, cfg.ProbeTimeout)
	var punchAddr net.Addr
	punchOK := false
	if direct == nil && len(resp.UDP) > 0 {
		punchAddr, punchOK = AttemptPunch(punch, resp.UDP, cfg.PunchTimeout)
	}
	choice := ChoosePath(Observation{Routable: routable, PunchOK: punchOK})
	if err := sendDecide(ctx, cfg.SchedAddr, resp.Ticket, choice); err != nil {
		if direct != nil {
			_ = direct.Close()
		}
		return nil, err
	}

	r := &route{ticket: resp.Ticket, path: choice.Via}
	switch choice.Kind {
	case "udp":
		r.conn = newUDPStream(punch, punchAddr)
		closePunch = false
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
	if err := writeMsg(conn, msg); err != nil {
		return err
	}
	resp, err := readMsg(reader)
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
	if err := writeMsg(conn, message{Op: opRedeem, Ticket: ticket, Role: role}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	resp, err := readMsg(reader)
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

func probeTCP(ctx context.Context, addrs []string, timeout time.Duration) ([]string, net.Conn) {
	for _, addr := range addrs {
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

func acceptLocal(ctx context.Context, ln net.Listener, cfg JoinConfig, first *route) {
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
				next, err := attachRoute(ctx, cfg)
				if err != nil {
					return
				}
				upstream = next
			}
			var peer func(int)
			if upstream.path == "peer" && cfg.Meter != nil {
				peer = cfg.Meter.addPeer
			}
			spliceContext(ctx, local, upstream.conn, peer)
		})
	}
}
