package server

import (
	"net"
	"time"

	"developer-mount/internal/protocol"
)

func (s *Server) denyReadOnly(conn net.Conn, header protocol.Header) bool {
	s.mountsMu.Lock()
	rec, ok := s.mounts[header.SessionID]
	s.mountsMu.Unlock()
	if ok && rec.ReadOnly {
		s.writeError(conn, header, protocol.ErrAccessDenied, "read-only token cannot modify workspace", false, nil)
		return true
	}
	return false
}

// AccessToken is a server-issued credential. The primary AuthToken remains
// read-write. Additional tokens may be read-only collaborators.
type AccessToken struct {
	Token     string `json:"token"`
	Principal string `json:"principal"`
	ReadOnly  bool   `json:"read_only"`
}

// MountRecord is the status/audit view of who mounted which workspace root.
type MountRecord struct {
	SessionID        uint64 `json:"session_id"`
	Principal        string `json:"principal"`
	ClientInstanceID string `json:"client_instance_id,omitempty"`
	MountName        string `json:"mount_name,omitempty"`
	RootPath         string `json:"root_path"`
	ReadOnly         bool   `json:"read_only"`
	MountedAt        string `json:"mounted_at"`
}

func (s *Server) lookupToken(token string) (AccessToken, bool) {
	if issued, ok := s.verifyIssuedToken(token); ok {
		return issued, true
	}
	if s.RequireExchangedToken {
		return AccessToken{}, false
	}
	return s.lookupBootstrapToken(token)
}

func (s *Server) recordMount(sessionID uint64, rec MountRecord) {
	if s.mounts == nil {
		s.mounts = map[uint64]MountRecord{}
	}
	s.mountsMu.Lock()
	defer s.mountsMu.Unlock()
	if rec.MountedAt == "" {
		rec.MountedAt = time.Now().UTC().Format(time.RFC3339)
	}
	s.mounts[sessionID] = rec
}

func (s *Server) removeMount(sessionID uint64) {
	s.mountsMu.Lock()
	defer s.mountsMu.Unlock()
	delete(s.mounts, sessionID)
}

func (s *Server) SnapshotMounts() []MountRecord {
	s.mountsMu.Lock()
	defer s.mountsMu.Unlock()
	out := make([]MountRecord, 0, len(s.mounts))
	for _, rec := range s.mounts {
		out = append(out, rec)
	}
	return out
}
