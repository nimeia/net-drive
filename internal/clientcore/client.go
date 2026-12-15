package clientcore

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"developer-mount/internal/buildinfo"
)

const (
	defaultClientName     = "devmount-client"
	defaultMountName      = "workspace-dev"
	defaultDialTimeout    = 10 * time.Second
	defaultRequestTimeout = 10 * time.Second
)

type Client struct {
	Addr           string
	Conn           net.Conn
	Dial           func(network, addr string) (net.Conn, error)
	DialTimeout    time.Duration
	RequestTimeout time.Duration
	TLSConfig      *tls.Config
	SessionID      uint64
	RootNodeID     uint64

	reqMu        requestGate
	binaryData   bool // negotiated for Conn, protected by reqMu
	nextReqID    atomic.Uint64
	disconnected chan struct{}

	stateMu sync.RWMutex
	state   RuntimeState
}

type RuntimeState struct {
	ClientName              string
	ClientVersion           string
	ClientInstanceID        string
	MountName               string
	LeaseSeconds            uint32
	SessionExpiresAt        string
	SessionState            string
	PrincipalID             string
	DisplayName             string
	GrantedFeatures         []string
	ServerName              string
	ServerVersion           string
	SelectedProtocolVersion uint8
	ServerCapabilities      []string
	TrackedHandles          map[uint64]TrackedHandle
	TrackedDirCursors       map[uint64]TrackedDirCursor
	TrackedWatches          map[uint64]TrackedWatch
	TrackedNodes            map[uint64]struct{}
	LastHeartbeatAt         time.Time
	LastHeartbeatError      string
}

func New(addr string) *Client {
	c := &Client{Addr: addr, RootNodeID: 1, DialTimeout: defaultDialTimeout, RequestTimeout: defaultRequestTimeout}
	c.nextReqID.Store(1)
	c.disconnected = make(chan struct{}, 1)
	c.state = RuntimeState{
		ClientName:        defaultClientName,
		ClientVersion:     buildinfo.Version,
		MountName:         defaultMountName,
		TrackedHandles:    map[uint64]TrackedHandle{},
		TrackedDirCursors: map[uint64]TrackedDirCursor{},
		TrackedWatches:    map[uint64]TrackedWatch{},
		TrackedNodes:      map[uint64]struct{}{1: {}},
	}
	return c
}

func (c *Client) Connect() error {
	return c.connectContext(context.Background())
}

func (c *Client) connectContext(ctx context.Context) error {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	if c.Conn != nil {
		return fmt.Errorf("client is already connected")
	}
	var conn net.Conn
	var err error
	if c.Dial != nil {
		conn, err = c.Dial("tcp", c.Addr)
	} else {
		timeout := c.DialTimeout
		if timeout <= 0 {
			timeout = defaultDialTimeout
		}
		dialer := net.Dialer{Timeout: timeout}
		if c.TLSConfig != nil {
			tlsDialer := tls.Dialer{NetDialer: &dialer, Config: c.TLSConfig.Clone()}
			conn, err = tlsDialer.DialContext(ctx, "tcp", c.Addr)
		} else {
			conn, err = dialer.DialContext(ctx, "tcp", c.Addr)
		}
	}
	if err != nil {
		return err
	}
	// A custom Dial has no context parameter and can finish after unmount.
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return err
	}
	c.Conn = conn
	c.binaryData = false
	return nil
}

func (c *Client) Close() error {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	if c.Conn == nil {
		return nil
	}
	conn := c.Conn
	c.Conn = nil
	c.binaryData = false
	return conn.Close()
}

func (c *Client) sessionID() uint64 {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.SessionID
}

func (c *Client) setSessionID(sessionID uint64) {
	c.stateMu.Lock()
	c.SessionID = sessionID
	c.stateMu.Unlock()
}

func (c *Client) SnapshotState() RuntimeState {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.state.clone()
}

func (c *Client) SnapshotRecoveryState() RecoverySnapshot {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.state.recoverySnapshot(c.SessionID)
}
