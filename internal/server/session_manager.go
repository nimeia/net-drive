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

type SessionManager struct {
	nextID   atomic.Uint64
	mu       observedRWMutex
	sessions map[uint64]Session
}

func NewSessionManager() *SessionManager {
	mgr := &SessionManager{sessions: make(map[uint64]Session)}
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
	m.sessions[id] = s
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
	if now.After(s.ExpiresAt) {
		s.State = "expired"
		m.sessions[id] = s
		return s, true, false
	}
	s.ExpiresAt = now.Add(time.Duration(s.LeaseSeconds) * time.Second)
	s.State = "active"
	s.Cleaned = false
	m.sessions[id] = s
	return s, true, true
}

func (m *SessionManager) ValidateActive(id uint64, now time.Time) (Session, bool, bool) {
	m.mu.RLock()
	s, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return Session{}, false, false
	}
	if now.After(s.ExpiresAt) || s.State != "active" {
		return s, true, false
	}
	return s, true, true
}

func (m *SessionManager) Resume(id uint64, clientInstanceID string, now time.Time) (Session, bool, bool, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return Session{}, false, false, false
	}
	if s.ClientInstanceID != clientInstanceID {
		return s, true, false, false
	}
	if now.After(s.ExpiresAt) || s.State != "active" {
		s.State = "expired"
		m.sessions[id] = s
		return s, true, false, true
	}
	s.ExpiresAt = now.Add(time.Duration(s.LeaseSeconds) * time.Second)
	s.State = "active"
	s.Cleaned = false
	m.sessions[id] = s
	return s, true, true, true
}

func (m *SessionManager) MarkExpiredForCleanup(now time.Time) []uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	expired := make([]uint64, 0)
	for id, session := range m.sessions {
		if session.State == "active" && !now.Before(session.ExpiresAt) {
			session.State = "expired"
		}
		if session.State == "expired" && !session.Cleaned {
			session.Cleaned = true
			expired = append(expired, id)
		}
		if session.State == "expired" && now.Sub(session.ExpiresAt) > time.Hour {
			delete(m.sessions, id)
			continue
		}
		m.sessions[id] = session
	}
	return expired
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
