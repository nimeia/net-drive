package server

import (
	"crypto/rand"
	"encoding/binary"
	"sort"
	"sync/atomic"
	"time"
)

type Session struct {
	ID               uint64
	PrincipalID      string
	ClientInstanceID string
	LeaseSeconds     uint32
	ExpiresAt        time.Time
	State            string
	Cleaned          bool
}

func (s *Session) activeAt(now time.Time) bool {
	return s.State == "active" && now.Before(s.ExpiresAt)
}

func (s *Session) renew(now time.Time) bool {
	if !s.activeAt(now) {
		s.State = "expired"
		return false
	}
	// A request on another connection may already have extended the lease.
	if next := now.Add(time.Duration(s.LeaseSeconds) * time.Second); next.After(s.ExpiresAt) {
		s.ExpiresAt = next
	}
	return true
}

type sessionRecord struct {
	Session
	inFlight atomic.Int64
}

type SessionManager struct {
	nextID   atomic.Uint64
	mu       observedRWMutex
	sessions map[uint64]*sessionRecord
}

func NewSessionManager() *SessionManager {
	mgr := &SessionManager{sessions: make(map[uint64]*sessionRecord)}
	mgr.nextID.Store(1000)
	return mgr
}

func (m *SessionManager) Create(principalID, clientInstanceID string, leaseSeconds uint32, now time.Time) Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.newSessionIDLocked()
	s := Session{
		ID:               id,
		PrincipalID:      principalID,
		ClientInstanceID: clientInstanceID,
		LeaseSeconds:     leaseSeconds,
		ExpiresAt:        now.Add(time.Duration(leaseSeconds) * time.Second),
		State:            "active",
	}
	m.sessions[id] = &sessionRecord{Session: s}
	return s
}

func (m *SessionManager) newSessionIDLocked() uint64 {
	for range 8 {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err == nil {
			id := binary.BigEndian.Uint64(raw[:])
			if id != 0 {
				if _, exists := m.sessions[id]; !exists {
					return id
				}
			}
		}
	}
	for {
		id := m.nextID.Add(1)
		if _, exists := m.sessions[id]; !exists {
			return id
		}
	}
}

func (m *SessionManager) Heartbeat(id uint64, now time.Time) (Session, bool, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return Session{}, false, false
	}
	active := s.renew(now)
	return s.Session, true, active
}

func (m *SessionManager) ValidateActive(id uint64, now time.Time) (Session, bool, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok {
		return Session{}, false, false
	}
	return s.Session, true, s.activeAt(now)
}

// Count accepted requests before releasing the session lock. A slow open or
// recovery can publish resources after expiry, so cleanup must wait for them.
func (m *SessionManager) beginRequest(id uint64, now time.Time) (*sessionRecord, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.sessions[id]
	if s == nil || !s.activeAt(now) {
		return s, false
	}
	s.inFlight.Add(1)
	return s, true
}

func (m *SessionManager) Resume(id uint64, clientInstanceID string, now time.Time) (Session, bool, bool, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return Session{}, false, false, false
	}
	if s.ClientInstanceID != clientInstanceID {
		return s.Session, true, false, false
	}
	active := s.renew(now)
	return s.Session, true, active, true
}

func (m *SessionManager) MarkExpiredForCleanup(now time.Time) []uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	expired := make([]uint64, 0)
	for id, session := range m.sessions {
		if session.State == "active" && !now.Before(session.ExpiresAt) {
			session.State = "expired"
		}
		if session.State != "expired" || session.inFlight.Load() != 0 {
			continue
		}
		if !session.Cleaned {
			session.Cleaned = true
			expired = append(expired, id)
		}
		if now.Sub(session.ExpiresAt) > time.Hour {
			delete(m.sessions, id)
		}
	}
	return expired
}

func (m *SessionManager) closeAll() {
	m.mu.Lock()
	clear(m.sessions)
	m.mu.Unlock()
}

// SessionInfo is one session for an operator display. It has no credential.
type SessionInfo struct {
	ID               uint64
	ClientInstanceID string
	State            string
	ExpiresAt        time.Time
}

// List returns the current sessions. An active session past its expiry is reported as expired.
func (m *SessionManager) List(now time.Time) []SessionInfo {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]SessionInfo, 0, len(m.sessions))
	for _, session := range m.sessions {
		state := session.State
		if state == "active" && !now.Before(session.ExpiresAt) {
			state = "expired"
		}
		out = append(out, SessionInfo{
			ID:               session.ID,
			ClientInstanceID: session.ClientInstanceID,
			State:            state,
			ExpiresAt:        session.ExpiresAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *SessionManager) Counts() (total, active int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	total = len(m.sessions)
	for _, session := range m.sessions {
		if session.State == "active" {
			active++
		}
	}
	return total, active
}
