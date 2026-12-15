package schedule

import (
	"sort"
	"time"
)

const eventLimit = 80

// Event is one operator-visible scheduler action. Detail is a fixed
// error string and never the registration credential.
type Event struct {
	At          time.Time
	Kind        string
	WorkspaceID string
	Ticket      string
	Path        string
	Via         string
	Detail      string
}

// WorkspaceInfo is one registered workspace. The credential is omitted.
type WorkspaceInfo struct {
	ID    string
	State string
	TCP   []string
	UDP   []string
	Since time.Time
	Last  time.Time
}

// SessionInfo is one client attach. Phase is pending, peer, relay,
// splicing, or closed.
type SessionInfo struct {
	Ticket      string
	WorkspaceID string
	Path        string
	Via         string
	Addr        string
	Phase       string
	Opened      time.Time
}

// Snapshot is a display copy of scheduler state. It never includes
// registration credentials.
type Snapshot struct {
	Workspaces []WorkspaceInfo
	Sessions   []SessionInfo
	Events     []Event
	PeerBytes  int64
	RelayBytes int64
	Relay      RelayStats
}

type workspaceInfo struct {
	since time.Time
	last  time.Time
}

func (s *Service) note(ev Event) {
	if s == nil {
		return
	}
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	s.events = append(s.events, ev)
	if len(s.events) > eventLimit {
		s.events = append([]Event(nil), s.events[len(s.events)-eventLimit:]...)
	}
}

// Snapshot copies the workspaces, attach sessions, and recent events.
func (s *Service) Snapshot() Snapshot {
	if s == nil {
		return Snapshot{}
	}
	s.mu.Lock()
	workspaces := make([]WorkspaceInfo, 0, len(s.controls))
	for id, ctrl := range s.controls {
		if ctrl == nil {
			continue
		}
		adv := s.adverts[id]
		info := s.seen[id]
		workspaces = append(workspaces, WorkspaceInfo{
			ID:    id,
			State: stateOnline,
			TCP:   append([]string(nil), adv.tcp...),
			UDP:   append([]string(nil), adv.udp...),
			Since: info.since,
			Last:  info.last,
		})
	}
	sessions := make([]*attachSession, 0, len(s.sessions))
	tickets := make([]string, 0, len(s.sessions))
	for ticket, session := range s.sessions {
		if session == nil {
			continue
		}
		sessions = append(sessions, session)
		tickets = append(tickets, ticket)
	}
	s.mu.Unlock()

	sort.Slice(workspaces, func(i, j int) bool {
		return workspaces[i].ID < workspaces[j].ID
	})
	outSessions := make([]SessionInfo, 0, len(sessions))
	for i, session := range sessions {
		session.mu.Lock()
		outSessions = append(outSessions, SessionInfo{
			Ticket:      tickets[i],
			WorkspaceID: session.workspaceID,
			Path:        session.path,
			Via:         session.via,
			Addr:        session.addr,
			Phase:       sessionPhase(session),
			Opened:      session.opened,
		})
		session.mu.Unlock()
	}
	sort.Slice(outSessions, func(i, j int) bool {
		if outSessions[i].Opened.Equal(outSessions[j].Opened) {
			return outSessions[i].Ticket < outSessions[j].Ticket
		}
		return outSessions[i].Opened.Before(outSessions[j].Opened)
	})

	s.eventMu.Lock()
	events := append([]Event(nil), s.events...)
	s.eventMu.Unlock()
	return Snapshot{
		Workspaces: workspaces,
		Sessions:   outSessions,
		Events:     events,
		PeerBytes:  s.PeerBytes(),
		RelayBytes: s.RelayBytes(),
		Relay:      s.relays.snapshot(),
	}
}

func sessionPhase(session *attachSession) string {
	switch {
	case session.closed:
		return "closed"
	case session.paired:
		return "splicing"
	case session.path == "peer":
		return "peer"
	case session.path == "relay":
		return "relay"
	default:
		return "pending"
	}
}
