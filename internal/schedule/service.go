package schedule

import (
	"bufio"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	stateOnline = "online"

	opRegister  = "register"
	opAttach    = "attach"
	opPeer      = "peer"
	opDecide    = "decide"
	opRedeem    = "redeem"
	opHeartbeat = "heartbeat"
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
	peerBytes  atomic.Int64
	relayBytes atomic.Int64

	eventMu sync.Mutex
	events  []Event
}

type advertised struct {
	tcp []string
	udp []string
}

type controlConn struct {
	mu   sync.Mutex
	conn net.Conn
	stop chan struct{}
}

func (c *controlConn) write(msg message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return writeMsg(c.conn, msg)
}

type relaySide struct {
	conn   net.Conn
	reader *bufio.Reader
}

type attachSession struct {
	mu          sync.Mutex
	workspaceID string
	path        string
	via         string
	addr        string
	opened      time.Time
	decided     bool
	used        bool
	paired      bool
	closed      bool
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

// Serve accepts scheduling connections until the listener closes.
func (s *Service) Serve(ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go s.handle(conn)
	}
}

func (s *Service) handle(conn net.Conn) {
	reader := bufio.NewReader(conn)
	msg, err := readMsg(reader)
	if err != nil {
		_ = conn.Close()
		return
	}
	switch msg.Op {
	case opRegister:
		s.register(conn, msg)
	case opAttach:
		s.attach(conn, msg)
		_ = conn.Close()
	case opDecide:
		s.decide(conn, msg)
		_ = conn.Close()
	case opRedeem:
		if !s.redeem(conn, reader, msg) {
			_ = conn.Close()
		}
	default:
		_ = writeMsg(conn, message{Op: msg.Op, OK: false, Error: "unknown op"})
		_ = conn.Close()
	}
}

func (s *Service) register(conn net.Conn, msg message) {
	if err := s.registry.Register(msg.WorkspaceID, msg.Credential); err != nil {
		s.note(Event{Kind: "reject", WorkspaceID: msg.WorkspaceID, Detail: err.Error()})
		_ = writeMsg(conn, message{Op: opRegister, OK: false, Error: err.Error()})
		_ = conn.Close()
		return
	}
	now := time.Now()
	ctrl := &controlConn{conn: conn, stop: make(chan struct{})}
	s.mu.Lock()
	if old := s.controls[msg.WorkspaceID]; old != nil {
		close(old.stop)
		_ = old.conn.Close()
	}
	s.controls[msg.WorkspaceID] = ctrl
	s.adverts[msg.WorkspaceID] = advertised{
		tcp: append([]string(nil), msg.TCP...),
		udp: append([]string(nil), msg.UDP...),
	}
	info := s.seen[msg.WorkspaceID]
	if info.since.IsZero() {
		info.since = now
	}
	info.last = now
	s.seen[msg.WorkspaceID] = info
	notify := s.onRegister
	s.mu.Unlock()

	response := message{Op: opRegister, OK: true, WorkspaceID: msg.WorkspaceID, State: stateOnline}
	if err := ctrl.write(response); err != nil {
		_ = conn.Close()
		return
	}
	if notify != nil {
		notify(msg.WorkspaceID, stateOnline)
	}
	s.note(Event{Kind: "register", WorkspaceID: msg.WorkspaceID, At: now})
	go s.keepalive(ctrl)
}

func (s *Service) keepalive(ctrl *controlConn) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctrl.stop:
			return
		case <-ticker.C:
			if err := ctrl.write(message{Op: opHeartbeat}); err != nil {
				return
			}
		}
	}
}

func (s *Service) attach(conn net.Conn, msg message) {
	if !s.registry.workspaceOnline(msg.WorkspaceID) {
		s.note(Event{Kind: "miss", WorkspaceID: msg.WorkspaceID})
		_ = writeMsg(conn, message{Op: opAttach, OK: false, Error: "workspace offline"})
		return
	}
	ticket, err := s.registry.Issue(msg.WorkspaceID)
	if err != nil {
		_ = writeMsg(conn, message{Op: opAttach, OK: false, Error: err.Error()})
		return
	}
	session := &attachSession{workspaceID: msg.WorkspaceID, opened: time.Now()}
	s.mu.Lock()
	s.sessions[ticket] = session
	advert := s.adverts[msg.WorkspaceID]
	s.mu.Unlock()

	// Tell the workspace before the client so both punch windows overlap.
	if err := s.writeControl(msg.WorkspaceID, message{
		Op:          opPeer,
		Ticket:      ticket,
		WorkspaceID: msg.WorkspaceID,
		TCP:         append([]string(nil), msg.TCP...),
		UDP:         append([]string(nil), msg.UDP...),
	}); err != nil {
		_ = writeMsg(conn, message{Op: opAttach, OK: false, Error: err.Error()})
		return
	}
	_ = writeMsg(conn, message{
		Op:          opAttach,
		OK:          true,
		WorkspaceID: msg.WorkspaceID,
		State:       stateOnline,
		Ticket:      ticket,
		TCP:         append([]string(nil), advert.tcp...),
		UDP:         append([]string(nil), advert.udp...),
	})
	s.note(Event{Kind: "attach", WorkspaceID: msg.WorkspaceID, Ticket: ticket})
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
	session.decided = true
	session.path = msg.Path
	session.via = msg.Via
	session.addr = msg.Addr
	if msg.Path == "peer" {
		if err := s.registry.Consume(msg.Ticket); err != nil {
			session.used = true
			session.mu.Unlock()
			_ = writeMsg(conn, message{Op: opDecide, OK: false, Error: errTicketUsed.Error()})
			return
		}
		session.used = true
	}
	workspaceID := session.workspaceID
	forward := message{Op: opDecide, OK: true, Ticket: msg.Ticket, Path: msg.Path, Via: msg.Via, Addr: msg.Addr}
	session.mu.Unlock()

	if err := s.writeControl(workspaceID, forward); err != nil {
		_ = writeMsg(conn, message{Op: opDecide, OK: false, Error: err.Error()})
		return
	}
	_ = writeMsg(conn, message{Op: opDecide, OK: true, Ticket: msg.Ticket, Path: msg.Path, Via: msg.Via})
	s.note(Event{Kind: "decide", WorkspaceID: workspaceID, Ticket: msg.Ticket, Path: msg.Path, Via: msg.Via})
}

func (s *Service) redeem(conn net.Conn, reader *bufio.Reader, msg message) bool {
	session := s.session(msg.Ticket)
	if session == nil {
		_ = writeMsg(conn, message{Op: opRedeem, OK: false, Error: errTicketUsed.Error()})
		return false
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.path == "peer" || session.used || session.paired {
		_ = writeMsg(conn, message{Op: opRedeem, OK: false, Error: errTicketUsed.Error()})
		return false
	}
	if session.path != "relay" {
		_ = writeMsg(conn, message{Op: opRedeem, OK: false, Error: "path not ready"})
		return false
	}
	side := &relaySide{conn: conn, reader: reader}
	switch msg.Role {
	case "client":
		if session.client != nil {
			_ = writeMsg(conn, message{Op: opRedeem, OK: false, Error: errTicketUsed.Error()})
			return false
		}
		session.client = side
	case "workspace":
		if session.workspace != nil {
			_ = writeMsg(conn, message{Op: opRedeem, OK: false, Error: errTicketUsed.Error()})
			return false
		}
		session.workspace = side
	default:
		_ = writeMsg(conn, message{Op: opRedeem, OK: false, Error: "role required"})
		return false
	}
	if session.client == nil || session.workspace == nil {
		_ = writeMsg(conn, message{Op: opRedeem, OK: true, Ticket: msg.Ticket, Path: "relay"})
		return true
	}
	if err := s.registry.Consume(msg.Ticket); err != nil {
		_ = writeMsg(conn, message{Op: opRedeem, OK: false, Error: errTicketUsed.Error()})
		return false
	}
	session.paired = true
	session.used = true
	client := session.client
	workspace := session.workspace
	workspaceID := session.workspaceID
	if err := writeMsg(conn, message{Op: opRedeem, OK: true, Ticket: msg.Ticket, Path: "relay"}); err != nil {
		return false
	}
	s.note(Event{Kind: "splice", WorkspaceID: workspaceID, Ticket: msg.Ticket, Path: "relay"})
	go func() {
		splice(
			prefixConn{Conn: client.conn, reader: client.reader},
			prefixConn{Conn: workspace.conn, reader: workspace.reader},
			s.addRelay,
		)
		session.mu.Lock()
		session.closed = true
		session.mu.Unlock()
		s.note(Event{Kind: "end", WorkspaceID: workspaceID, Ticket: msg.Ticket, Path: "relay"})
	}()
	return true
}

func (s *Service) session(ticket string) *attachSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[ticket]
}

func (s *Service) writeControl(id string, msg message) error {
	s.mu.Lock()
	ctrl := s.controls[id]
	s.mu.Unlock()
	if ctrl == nil {
		return errors.New("workspace offline")
	}
	return ctrl.write(msg)
}
