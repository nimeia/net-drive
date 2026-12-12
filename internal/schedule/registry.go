package schedule

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"sync"
)

// errTicketUsed is the second-use failure for a one-time attach ticket.
var errTicketUsed = errors.New("ticket used")

type workspaceRecord struct {
	credential []byte
	online     bool
}

// Registry records which workspaces are online and issues one-time attach tickets.
// The registration credential is not the mount token.
type Registry struct {
	mu         sync.Mutex
	workspaces map[string]*workspaceRecord
	tickets    map[string]struct{}
}

func NewRegistry() *Registry {
	return &Registry{
		workspaces: map[string]*workspaceRecord{},
		tickets:    map[string]struct{}{},
	}
}

// Register stores a workspace under its relay credential.
// Registering the same id again with the same credential refreshes it.
// An empty credential is rejected. A different secret is rejected.
func (r *Registry) Register(id, credential string) error {
	if id == "" || credential == "" {
		return errors.New("workspace id and credential are required")
	}
	secret := []byte(credential)
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing := r.workspaces[id]; existing != nil {
		if !credentialMatch(existing.credential, secret) {
			return errors.New("credential rejected")
		}
		existing.online = true
		return nil
	}
	stored := make([]byte, len(secret))
	copy(stored, secret)
	r.workspaces[id] = &workspaceRecord{credential: stored, online: true}
	return nil
}

// Authorize reports whether secret is the workspace registration credential.
// The mount token must not authorize a workspace.
func (r *Registry) Authorize(id, secret string) bool {
	if id == "" || secret == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	existing := r.workspaces[id]
	if existing == nil || !existing.online {
		return false
	}
	return credentialMatch(existing.credential, []byte(secret))
}

// Issue returns a fresh one-time ticket for an online workspace.
func (r *Registry) Issue(id string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing := r.workspaces[id]
	if existing == nil || !existing.online {
		return "", errors.New("workspace offline")
	}
	for {
		ticket, err := newTicket()
		if err != nil {
			return "", err
		}
		if _, taken := r.tickets[ticket]; taken {
			continue
		}
		r.tickets[ticket] = struct{}{}
		return ticket, nil
	}
}

// Consume accepts a ticket once. A second consume returns errTicketUsed.
func (r *Registry) Consume(ticket string) error {
	if ticket == "" {
		return errTicketUsed
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.tickets[ticket]; !ok {
		return errTicketUsed
	}
	delete(r.tickets, ticket)
	return nil
}

func (r *Registry) offline(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing := r.workspaces[id]; existing != nil {
		existing.online = false
	}
}

func (r *Registry) workspaceOnline(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing := r.workspaces[id]
	return existing != nil && existing.online
}

func credentialMatch(stored, given []byte) bool {
	if len(stored) != len(given) {
		subtle.ConstantTimeCompare(stored, stored)
		return false
	}
	return subtle.ConstantTimeCompare(stored, given) == 1
}

func newTicket() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
