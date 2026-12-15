package schedule

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	stateOnline         = "online"
	attachTimeout       = 5 * time.Second
	controlTimeout      = 5 * time.Second
	readyTimeout        = 2 * time.Second
	heartbeatInterval   = 10 * time.Second
	registrationTimeout = 3 * heartbeatInterval

	opRegister  = "register"
	opAttach    = "attach"
	opPeer      = "peer"
	opDecide    = "decide"
	opRedeem    = "redeem"
	opHeartbeat = "heartbeat"
	opReady     = "ready"
	opCancel    = "cancel"
)

// Service schedules workspace registration and splices relay byte streams.
// It does not parse the mount protocol and does not terminate TLS.
type Service struct {
	registry   *Registry
	onRegister func(workspaceID, state string)

	mu         sync.Mutex
	controls   map[string]*controlConn
	adverts    map[string]advertised
	seen       map[string]workspaceInfo
	sessions   map[string]*attachSession
	recent     []string
	peerBytes  atomic.Int64
	relayBytes atomic.Int64
	relays     relayPool

	eventMu sync.Mutex
	events  []Event
}

type advertised struct {
	tcp []string
	udp []string
}

type controlConn struct {
	mu      sync.Mutex
	conn    net.Conn
	stop    chan struct{}
	confirm bool
	pending map[string]*attachSession // guarded by Service.mu
}

func (c *controlConn) write(msg message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(controlTimeout))
	return writeMsg(c.conn, msg)
}

type attachSession struct {
	mu          sync.Mutex
	workspaceID string
	control     *controlConn
	ready       chan message
	path        string
	via         string
	addr        string
	opened      time.Time
	decided     bool
	used        bool
	paired      bool
	reserved    bool
	closed      bool
	retired     bool
	expiry      *time.Timer
	client      *relaySide
	workspace   *relaySide
}

// NewService returns a scheduler and byte forwarder that share one registry.
func NewService() *Service {
	return &Service{
		registry: NewRegistry(),
		controls: map[string]*controlConn{},
		adverts:  map[string]advertised{},
		seen:     map[string]workspaceInfo{},
		sessions: map[string]*attachSession{},
	}
}

// OnRegister is called after a workspace registration is accepted.
// The command uses it to print the workspace id and online state.
func (s *Service) OnRegister(fn func(workspaceID, state string)) {
	s.mu.Lock()
	s.onRegister = fn
	s.mu.Unlock()
}

// PeerBytes is the mount-protocol payload copied on a direct peer path.
func (s *Service) PeerBytes() int64 {
	if s == nil {
		return 0
	}
	return s.peerBytes.Load()
}

// RelayBytes is the mount-protocol payload copied by the relay splice.
// Control JSON is not included.
func (s *Service) RelayBytes() int64 {
	if s == nil {
		return 0
	}
	return s.relayBytes.Load()
}

func (s *Service) addPeer(n int) {
	if s == nil || n <= 0 {
		return
	}
	s.peerBytes.Add(int64(n))
}

func (s *Service) addRelay(n int) {
	if n <= 0 {
		return
	}
	s.relayBytes.Add(int64(n))
}

// Serve accepts scheduling connections until the listener closes, then
// waits for its in-flight requests and splices to release their resources.
func (s *Service) Serve(ln net.Listener) error {
	ctx, cancel := context.WithCancel(context.Background())
	var handlers sync.WaitGroup
	defer handlers.Wait()
	d := listenDiscovery(ln.Addr())
	if d != nil {
		defer func() {
			_ = d.conn.Close()
			<-d.done
		}()
	}
	defer cancel()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		handlers.Go(func() { s.handle(ctx, conn, d) })
	}
}

func (s *Service) handle(ctx context.Context, conn net.Conn, d *discovery) {
	// Cancellation must also interrupt a peer partway through its first line.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(controlTimeout))
	reader := bufio.NewReader(conn)
	msg, err := readMsg(reader)
	if err != nil {
		_ = conn.Close()
		return
	}
	if !msg.Discover || !msg.Confirm || len(msg.UDP) == 0 || localControl(conn) {
		d = nil
	}
	switch msg.Op {
	case opRegister:
		s.register(conn, reader, msg, d)
	case opAttach:
		s.attach(conn, msg, d)
		_ = conn.Close()
	case opDecide:
		s.decide(conn, msg)
		_ = conn.Close()
	case opRedeem:
		if !s.redeem(ctx, conn, reader, msg) {
			_ = conn.Close()
		}
	default:
		_ = writeMsg(conn, message{Op: msg.Op, OK: false, Error: "unknown op"})
		_ = conn.Close()
	}
}

func (s *Service) register(conn net.Conn, reader *bufio.Reader, msg message, d *discovery) {
	ctrl := &controlConn{
		conn: conn, stop: make(chan struct{}), confirm: msg.Confirm,
		pending: make(map[string]*attachSession),
	}
	udp := msg.UDP
	if d != nil {
		udp = d.observe(ctrl.write, msg.UDP)
	}
	s.mu.Lock()
	if err := s.registry.Register(msg.WorkspaceID, msg.Credential); err != nil {
		s.mu.Unlock()
		s.note(Event{Kind: "reject", WorkspaceID: msg.WorkspaceID, Detail: err.Error()})
		_ = writeMsg(conn, message{Op: opRegister, OK: false, Error: err.Error()})
		_ = conn.Close()
		return
	}
	now := time.Now()
	old := s.controls[msg.WorkspaceID]
	// Reserve the first reply before publishing the control. A concurrent
	// attach must not send its peer message ahead of the registration reply.
	ctrl.mu.Lock()
	s.controls[msg.WorkspaceID] = ctrl
	s.adverts[msg.WorkspaceID] = advertised{
		tcp: append([]string(nil), msg.TCP...),
		udp: append([]string(nil), udp...),
	}
	info := s.seen[msg.WorkspaceID]
	if info.since.IsZero() {
		info.since = now
	}
	info.last = now
	s.seen[msg.WorkspaceID] = info
	notify := s.onRegister
	s.mu.Unlock()

	// Release the old registration's reservations before acknowledging its
	// replacement, which can immediately request the same relay quota.
	if old != nil {
		s.disconnect(old)
	}
	var heartbeat sync.WaitGroup
	defer heartbeat.Wait()
	defer func() {
		s.mu.Lock()
		current := s.controls[msg.WorkspaceID] == ctrl
		if current {
			delete(s.controls, msg.WorkspaceID)
			delete(s.adverts, msg.WorkspaceID)
			s.registry.offline(msg.WorkspaceID)
		}
		s.mu.Unlock()
		if current {
			s.disconnect(ctrl)
		}
	}()
	response := message{Op: opRegister, OK: true, WorkspaceID: msg.WorkspaceID, State: stateOnline, Confirm: msg.Confirm}
	s.note(Event{Kind: "register", WorkspaceID: msg.WorkspaceID, At: now})
	err := writeMsg(conn, response)
	ctrl.mu.Unlock()
	if err != nil {
		return
	}
	if notify != nil {
		notify(msg.WorkspaceID, stateOnline)
	}
	_ = conn.SetReadDeadline(time.Time{})
	heartbeat.Go(func() { s.keepalive(ctrl, msg.WorkspaceID, msg.UDP, d) })
	for {
		if ctrl.confirm {
			_ = conn.SetReadDeadline(time.Now().Add(registrationTimeout))
		}
		reply, err := readMsg(reader)
		if err != nil || !ctrl.confirm {
			return
		}
		if reply.Op == opHeartbeat {
			s.mu.Lock()
			if s.controls[msg.WorkspaceID] == ctrl {
				info := s.seen[msg.WorkspaceID]
				info.last = time.Now()
				s.seen[msg.WorkspaceID] = info
			}
			s.mu.Unlock()
			continue
		}
		if reply.Op != opReady {
			return
		}
		if session := s.session(reply.Ticket); session != nil {
			session.mu.Lock()
			if session.control == ctrl && session.decided && session.via == reply.Via {
				select {
				case session.ready <- reply:
				default:
				}
			}
			session.mu.Unlock()
		}
	}
}

// Only the caller that removed or replaced ctrl in s.controls owns teardown.
// New registrations for the same ID cannot add tickets to this map.
func (s *Service) disconnect(ctrl *controlConn) {
	close(ctrl.stop)
	_ = ctrl.conn.Close()
	s.mu.Lock()
	pending := ctrl.pending
	ctrl.pending = nil
	s.mu.Unlock()
	for ticket, session := range pending {
		s.retire(ticket, session)
	}
}

func (s *Service) keepalive(ctrl *controlConn, id string, local []string, d *discovery) {
	defer ctrl.conn.Close()
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctrl.stop:
			return
		case <-ticker.C:
			if err := ctrl.write(message{Op: opHeartbeat}); err != nil {
				return
			}
			if d != nil {
				udp := d.observe(ctrl.write, local)
				s.mu.Lock()
				if s.controls[id] == ctrl {
					adv := s.adverts[id]
					adv.udp = udp
					s.adverts[id] = adv
				}
				s.mu.Unlock()
			}
		}
	}
}

// Only two local control connections establish that loopback addresses refer
// to the same host. Remote clients must use a routable candidate or the relay.
func localControl(conn net.Conn) bool {
	addr, ok := conn.RemoteAddr().(*net.TCPAddr)
	return ok && addr.IP.IsLoopback()
}

func peerCandidates(addresses []string, allowLoopback bool) []string {
	if allowLoopback {
		return append([]string(nil), addresses...)
	}
	var candidates []string
	for _, addr := range addresses {
		host, _, err := net.SplitHostPort(addr)
		if err != nil || host == "" || strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
			continue
		}
		ip := net.ParseIP(host)
		if ip.IsLoopback() || ip.IsUnspecified() {
			continue
		}
		candidates = append(candidates, addr)
	}
	return candidates
}

func (s *Service) attach(conn net.Conn, msg message, d *discovery) {
	if !s.registry.workspaceOnline(msg.WorkspaceID) {
		s.note(Event{Kind: "miss", WorkspaceID: msg.WorkspaceID})
		_ = writeMsg(conn, message{Op: opAttach, OK: false, Error: "workspace offline"})
		return
	}
	if d != nil {
		msg.UDP = d.observe(func(m message) error { return writeMsg(conn, m) }, msg.UDP)
	}
	ticket, err := s.registry.Issue(msg.WorkspaceID)
	if err != nil {
		_ = writeMsg(conn, message{Op: opAttach, OK: false, Error: err.Error()})
		return
	}
	session := &attachSession{workspaceID: msg.WorkspaceID, opened: time.Now()}
	session.mu.Lock()
	s.mu.Lock()
	session.expiry = time.AfterFunc(attachTimeout, func() { s.retire(ticket, session) })
	s.sessions[ticket] = session
	advert := s.adverts[msg.WorkspaceID]
	workspace := s.controls[msg.WorkspaceID]
	session.control = workspace
	if workspace != nil {
		workspace.pending[ticket] = session
	}
	confirm := workspace != nil && workspace.confirm && msg.Confirm
	if confirm {
		session.ready = make(chan message, 1)
	}
	s.mu.Unlock()
	session.mu.Unlock()
	if workspace == nil {
		s.retire(ticket, session)
		_ = writeMsg(conn, message{Op: opAttach, Error: "workspace offline"})
		return
	}
	allowLoopback := localControl(workspace.conn) && localControl(conn)
	clientUDP := peerCandidates(msg.UDP, allowLoopback)
	workspaceUDP := peerCandidates(advert.udp, allowLoopback)
	if len(clientUDP) == 0 || len(workspaceUDP) == 0 {
		clientUDP, workspaceUDP = nil, nil
	}

	// Tell the workspace before the client so both punch windows overlap.
	if err := workspace.write(message{
		Op:          opPeer,
		Confirm:     confirm,
		Ticket:      ticket,
		WorkspaceID: msg.WorkspaceID,
		TCP:         peerCandidates(msg.TCP, allowLoopback),
		UDP:         clientUDP,
	}); err != nil {
		s.retire(ticket, session)
		_ = writeMsg(conn, message{Op: opAttach, OK: false, Error: err.Error()})
		return
	}
	s.note(Event{Kind: "attach", WorkspaceID: msg.WorkspaceID, Ticket: ticket})
	if err := writeMsg(conn, message{
		Op:          opAttach,
		Confirm:     confirm,
		OK:          true,
		WorkspaceID: msg.WorkspaceID,
		State:       stateOnline,
		Ticket:      ticket,
		TCP:         peerCandidates(advert.tcp, allowLoopback),
		UDP:         workspaceUDP,
	}); err != nil {
		s.retire(ticket, session)
		return
	}
}

func (s *Service) decide(conn net.Conn, msg message) {
	session := s.session(msg.Ticket)
	if session == nil {
		_ = writeMsg(conn, message{Op: opDecide, OK: false, Error: errTicketUsed.Error()})
		return
	}
	session.mu.Lock()
	if session.decided {
		session.mu.Unlock()
		_ = writeMsg(conn, message{Op: opDecide, OK: false, Error: errTicketUsed.Error()})
		return
	}
	if session.ready != nil && !((msg.Path == "peer" && (msg.Via == "udp" || msg.Via == "tcp")) ||
		(msg.Path == "relay" && msg.Via == "relay")) {
		session.mu.Unlock()
		_ = writeMsg(conn, message{Op: opDecide, Error: "invalid route"})
		return
	}
	session.decided = true
	ctrl, ready := session.control, session.ready
	if msg.Path == "relay" {
		// Reserve before asking the workspace to dial its bridge. The
		// reservation follows the ticket through setup, expiry and close.
		if !s.relays.reserve(session.workspaceID) {
			session.mu.Unlock()
			s.retire(msg.Ticket, session)
			s.note(Event{Kind: "capacity", WorkspaceID: session.workspaceID, Path: "relay"})
			_ = writeMsg(conn, message{Op: opDecide, Error: "relay capacity reached"})
			if ctrl.confirm {
				_ = ctrl.write(message{Op: opCancel, Ticket: msg.Ticket})
			}
			return
		}
		session.reserved = true
	}
	wait := ready != nil && msg.Via != "tcp"
	// A relay must be available to the workspace for its first redeem.
	// A proposed UDP route stays pending until its bridge is connected.
	if !wait || msg.Path == "relay" {
		session.path = msg.Path
	}
	session.via = msg.Via
	session.addr = msg.Addr
	workspaceID := session.workspaceID
	forward := message{Op: opDecide, OK: true, Ticket: msg.Ticket, Path: msg.Path, Via: msg.Via, Addr: msg.Addr}
	session.mu.Unlock()

	fail := func(reason string) {
		s.retire(msg.Ticket, session)
		_ = writeMsg(conn, message{Op: opDecide, Error: reason})
	}
	if err := ctrl.write(forward); err != nil {
		fail("workspace offline")
		return
	}
	if wait {
		select {
		case result, ok := <-ready:
			if !ok {
				fail("route expired")
				return
			}
			if !result.OK {
				fail(result.Error)
				return
			}
		case <-ctrl.stop:
			fail("workspace offline")
			return
		case <-time.After(readyTimeout):
			fail("workspace readiness timeout")
			return
		}
	}
	session.mu.Lock()
	if session.retired {
		session.mu.Unlock()
		fail("route expired")
		return
	}
	session.path = msg.Path
	session.mu.Unlock()
	if msg.Path == "peer" {
		s.retire(msg.Ticket, session)
	}
	s.note(Event{Kind: "decide", WorkspaceID: workspaceID, Ticket: msg.Ticket, Path: msg.Path, Via: msg.Via})
	if err := writeMsg(conn, message{Op: opDecide, OK: true, Ticket: msg.Ticket, Path: msg.Path, Via: msg.Via}); err != nil {
		s.retire(msg.Ticket, session)
	}
}

// addSide runs under session.mu. Reject duplicates without disturbing the
// first side or a splice that already owns the ticket.
func (session *attachSession) addSide(role string, side *relaySide) string {
	if session.path == "peer" || session.used || session.paired {
		return errTicketUsed.Error()
	}
	if session.path != "relay" {
		return "path not ready"
	}
	switch role {
	case "client":
		if session.ready != nil && session.workspace == nil {
			return "workspace not ready"
		}
		if session.client != nil {
			return errTicketUsed.Error()
		}
		session.client = side
	case "workspace":
		if session.workspace != nil {
			return errTicketUsed.Error()
		}
		session.workspace = side
	default:
		return "role required"
	}
	return ""
}

func (s *Service) redeem(ctx context.Context, conn net.Conn, reader *bufio.Reader, msg message) bool {
	session := s.session(msg.Ticket)
	if session == nil {
		_ = writeMsg(conn, message{Op: opRedeem, Error: errTicketUsed.Error()})
		return false
	}
	side := &relaySide{conn: conn, reader: reader}
	session.mu.Lock()
	if reason := session.addSide(msg.Role, side); reason != "" {
		session.mu.Unlock()
		_ = writeMsg(conn, message{Op: opRedeem, Error: reason})
		return false
	}
	paired := session.client != nil && session.workspace != nil
	if paired && s.registry.Consume(msg.Ticket) != nil {
		session.used = true
		session.mu.Unlock()
		_ = writeMsg(conn, message{Op: opRedeem, Error: errTicketUsed.Error()})
		s.retire(msg.Ticket, session)
		return false
	}
	if err := writeMsg(conn, message{Op: opRedeem, OK: true, Ticket: msg.Ticket, Path: "relay"}); err != nil {
		session.used = true
		session.mu.Unlock()
		s.retire(msg.Ticket, session)
		return false
	}
	if !paired {
		// Detect an abandoned first side without consuming payload that may
		// arrive early. Only the splice's reader needs to wait for Peek.
		peeked := make(chan struct{})
		side.peeked = peeked
		session.mu.Unlock()
		_, err := reader.Peek(1)
		close(peeked)
		if err != nil {
			s.retire(msg.Ticket, session)
		}
		return true
	}
	session.used, session.paired = true, true
	session.expiry.Stop()
	client, workspace := session.client, session.workspace
	workspaceID := session.workspaceID
	s.mu.Lock()
	delete(session.control.pending, msg.Ticket)
	s.mu.Unlock()
	session.mu.Unlock()
	_ = client.conn.SetDeadline(time.Time{})
	_ = workspace.conn.SetDeadline(time.Time{})
	s.note(Event{Kind: "splice", WorkspaceID: workspaceID, Ticket: msg.Ticket, Path: "relay"})
	s.spliceRelay(ctx, client, workspace)
	session.mu.Lock()
	session.closed = true
	session.mu.Unlock()
	s.retire(msg.Ticket, session)
	s.note(Event{Kind: "end", WorkspaceID: workspaceID, Ticket: msg.Ticket, Path: "relay"})
	return true
}

// Keep a bounded history for Snapshot, without retaining sockets or buffered
// readers. The timeout also reclaims a relay waiting for a missing peer.
func (s *Service) retire(ticket string, session *attachSession) {
	session.mu.Lock()
	if session.retired || (session.paired && !session.closed) {
		session.mu.Unlock()
		return
	}
	session.retired, session.decided, session.used = true, true, true
	_ = s.registry.Consume(ticket)
	if session.reserved {
		s.relays.release(session.workspaceID)
		session.reserved = false
	}
	session.closed = session.path != "peer"
	session.expiry.Stop()
	session.expiry = nil
	client, workspace := session.client, session.workspace
	session.client, session.workspace = nil, nil
	ctrl := session.control
	if session.ready != nil {
		// The workspace can disappear between redeem and its ready reply.
		// Every sender also holds session.mu and checks session.control.
		close(session.ready)
	}
	session.control, session.ready = nil, nil
	session.mu.Unlock()
	for _, side := range []*relaySide{client, workspace} {
		if side != nil {
			_ = side.conn.Close()
		}
	}
	s.mu.Lock()
	if ctrl != nil {
		delete(ctrl.pending, ticket)
	}
	s.recent = append(s.recent, ticket)
	if len(s.recent) > eventLimit {
		delete(s.sessions, s.recent[0])
		s.recent = s.recent[1:]
	}
	s.mu.Unlock()
}

func (s *Service) session(ticket string) *attachSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[ticket]
}
