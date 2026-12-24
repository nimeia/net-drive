package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"developer-mount/internal/protocol"
	"developer-mount/internal/transport"
)

const (
	serverReadTimeout  = 2 * time.Minute
	serverWriteTimeout = 30 * time.Second
	maxReadSize        = 4 * 1024 * 1024
	maxWriteSize       = 4 * 1024 * 1024
	maxDirEntries      = 4096
	maxRecoveryItems   = protocol.MaxRecoveryItems
)

type Server struct {
	Addr                  string
	RootPath              string
	AuthToken             string
	SessionManager        *SessionManager
	Backend               *metadataBackend
	Journal               *journalBroker
	JournalRetention      int
	Now                   func() time.Time
	StartedAt             time.Time
	Audit                 *AuditLogger
	Control               *controlObserver
	Faults                *faultLogObserver
	TLSConfig             *tls.Config
	OnServe               func(addr string)
	WatchInterval         time.Duration
	WatchMaxEntries       int
	MaxConnections        int
	DisableWatch          bool
	AccessTokens          []AccessToken
	TokenTTL              time.Duration
	TokenHMACKey          []byte
	SsoHMACKey            []byte
	RequireExchangedToken bool
	ExtraIgnoreDirs       []string
	mountsMu              sync.Mutex
	mounts                map[uint64]MountRecord
	workspaceWatcher      *workspaceWatcher
	running               atomic.Bool
	activeConns           atomic.Int64
	totalRequests         atomic.Uint64
	errorResponses        atomic.Uint64
	rejectedConns         atomic.Uint64
	closing               atomic.Bool
	lnMu                  sync.Mutex
	ln                    net.Listener
}

type connectionState struct {
	helloDone     bool
	binaryData    bool
	authenticated bool
	principalID   string
	sessionID     uint64
	serverVersion string
	serverName    string
	authFailures  int
	blocked       bool
	readOnly      bool
}

func New(addr string) *Server {
	return &Server{
		Addr:             addr,
		RootPath:         ".",
		AuthToken:        "devmount-dev-token",
		SessionManager:   NewSessionManager(),
		JournalRetention: 256,
		Control:          &controlObserver{},
		Faults:           &faultLogObserver{},
		Now:              time.Now,
		StartedAt:        time.Now(),
		WatchInterval:    time.Second,
		WatchMaxEntries:  maxSnapshotEntries,
		MaxConnections:   256,
	}
}

func (s *Server) ListenAndServe() error {
	if err := s.ValidateConfiguration(); err != nil {
		return err
	}
	if s.closing.Load() {
		return nil
	}
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return err
	}
	if s.TLSConfig != nil {
		ln = tls.NewListener(ln, s.TLSConfig)
	}
	defer ln.Close()
	return s.Serve(ln)
}

// Close stops the listener passed to Serve or ListenAndServe.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.closing.Store(true)
	s.lnMu.Lock()
	ln := s.ln
	s.lnMu.Unlock()
	if ln == nil {
		return nil
	}
	return ln.Close()
}

func (s *Server) setListener(ln net.Listener) {
	s.lnMu.Lock()
	s.ln = ln
	s.lnMu.Unlock()
}

func (s *Server) Serve(ln net.Listener) error {
	if err := s.ValidateConfiguration(); err != nil {
		return err
	}
	s.setListener(ln)
	defer s.setListener(nil)
	if s.closing.Load() {
		_ = ln.Close()
		return nil
	}
	if s.Backend == nil {
		backend, err := newMetadataBackend(s.RootPath)
		if err != nil {
			return err
		}
		s.Backend = backend
	}
	s.Backend.AddIgnoreDirs(s.ExtraIgnoreDirs)
	if root, err := os.OpenRoot(s.Backend.resolvedRoot); err == nil {
		s.Backend.fileRoot = root
		defer func() {
			s.Backend.fileRoot = nil
			_ = root.Close()
		}()
	}
	if s.Journal == nil {
		s.Journal = newJournalBroker(s.Backend, s.Now, s.JournalRetention)
	}
	stop := make(chan struct{})
	var workers sync.WaitGroup
	var connections sync.Map
	if !s.DisableWatch {
		watcher := newWorkspaceWatcher(s.Backend, s.Journal, s.WatchInterval, s.WatchMaxEntries)
		if err := watcher.Initialize(); err != nil {
			if !errors.Is(err, errWorkspaceScanLimit) {
				return err
			}
			log.Printf("workspace watcher degraded: %v", err)
		}
		s.workspaceWatcher = watcher
		workers.Go(func() { watcher.Run(stop) })
	}
	workers.Go(func() { s.reapExpiredSessions(stop) })
	s.running.Store(true)
	defer func() {
		s.running.Store(false)
		close(stop)
		// Wake idle decoders and drain requests before releasing their handles.
		connections.Range(func(key, _ any) bool {
			_ = key.(net.Conn).Close()
			return true
		})
		workers.Wait()
		s.Backend.CloseAll()
		s.Journal.CloseAll()
		s.SessionManager.closeAll()
	}()
	log.Printf("devmount server listening on %s root=%s", ln.Addr(), s.Backend.rootPath)
	_ = s.audit("server", "listen", "success", 0, 0, "", map[string]any{"addr": ln.Addr().String(), "root": s.Backend.rootPath})
	if s.OnServe != nil {
		s.OnServe(ln.Addr().String())
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		if !s.tryAcquireConnection() {
			s.rejectedConns.Add(1)
			_ = s.audit("connection", "accept", "denied", 0, 0, "", map[string]any{"reason": "connection_limit"})
			_ = conn.Close()
			continue
		}
		connections.Store(conn, struct{}{})
		workers.Go(func() {
			defer connections.Delete(conn)
			s.handleConn(conn)
		})
	}
}

func (s *Server) tryAcquireConnection() bool {
	for {
		current := s.activeConns.Load()
		if current >= int64(s.MaxConnections) {
			return false
		}
		if s.activeConns.CompareAndSwap(current, current+1) {
			return true
		}
	}
}

func (s *Server) appendEvent(event protocol.WatchEvent) {
	s.Journal.Append(event)
	if s.workspaceWatcher != nil {
		s.workspaceWatcher.MarkInternal(event)
	}
}

func (s *Server) reapExpiredSessions(stop <-chan struct{}) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.Backend.pruneExpiredCaches(s.Backend.now())
			for _, sessionID := range s.SessionManager.MarkExpiredForCleanup(s.Now()) {
				if s.Backend != nil {
					s.Backend.CloseSession(sessionID)
				}
				if s.Journal != nil {
					s.Journal.CloseSession(sessionID)
				}
			}
		case <-stop:
			return
		}
	}
}

func (s *Server) handleConn(conn net.Conn) {
	defer s.activeConns.Add(-1)
	defer conn.Close()
	state := connectionState{serverName: "devmount-server", serverVersion: ServerVersion}
	for {
		if err := conn.SetReadDeadline(time.Now().Add(serverReadTimeout)); err != nil {
			log.Printf("set read deadline: %v", err)
			return
		}
		header, payload, err := transport.DecodeFrame(conn)
		if err != nil {
			s.noteConnectionFault(err)
			return
		}
		s.dispatch(conn, &state, header, payload)
		if state.blocked {
			return
		}
	}
}

func (s *Server) dispatch(conn net.Conn, state *connectionState, header protocol.Header, payload []byte) {
	s.totalRequests.Add(1)
	binaryRequest := state.binaryData && header.Channel == protocol.ChannelData &&
		(header.Opcode == protocol.OpcodeReadReq || header.Opcode == protocol.OpcodeWriteReq) &&
		header.Flags == protocol.FlagRequest|protocol.FlagBinary
	if header.Flags != protocol.FlagRequest && !binaryRequest {
		s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid request flags or unsupported encoding", false, nil)
		return
	}
	var dispatch func(net.Conn, protocol.Header, []byte)
	switch header.Channel {
	case protocol.ChannelControl:
		s.dispatchControl(conn, state, header, payload)
		return
	case protocol.ChannelMetadata:
		dispatch = s.dispatchMetadata
	case protocol.ChannelData:
		dispatch = s.dispatchData
	case protocol.ChannelEvents:
		dispatch = s.dispatchEvents
	case protocol.ChannelRecovery:
		dispatch = s.dispatchRecovery
	default:
		s.writeError(conn, header, protocol.ErrUnsupportedOp, "channel not implemented", false, nil)
		return
	}
	session := s.requireActiveSession(conn, state, header)
	if session == nil {
		return
	}
	defer session.inFlight.Add(-1)
	dispatch(conn, header, payload)
}

func (s *Server) noteConnectionFault(err error) {
	if err == nil {
		return
	}
	if s.Faults != nil {
		if s.Faults.observeSuppressed(err) {
			return
		}
		s.Faults.observeLogged()
	}
	log.Printf("decode frame error: %v", err)
}

func (s *Server) dispatchControl(conn net.Conn, state *connectionState, header protocol.Header, payload []byte) {
	started := time.Now()
	op := ""
	failed := false
	defer func() {
		if op != "" && s.Control != nil {
			s.Control.observe(op, time.Since(started), failed)
		}
	}()
	switch header.Opcode {
	case protocol.OpcodeHelloReq:
		op = "hello"
		req, err := transport.DecodePayload[protocol.HelloReq](payload)
		if err != nil {
			failed = true
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid hello payload", false, nil)
			return
		}
		selected := uint8(0)
		for _, version := range req.SupportedProtocolVersions {
			if version == protocol.Version {
				selected = version
				break
			}
		}
		if selected == 0 {
			failed = true
			s.writeError(conn, header, protocol.ErrUnsupportedVersion, "no compatible protocol version", false, nil)
			return
		}
		state.helloDone = true
		state.binaryData = slices.Contains(req.Capabilities.Features, protocol.FeatureBinaryData)
		caps := protocol.DefaultCapabilities()
		caps.Features = append(append([]string(nil), caps.Features...), protocol.FeatureTokenExchange)
		resp := protocol.HelloResp{
			ServerName:              state.serverName,
			ServerVersion:           state.serverVersion,
			SelectedProtocolVersion: selected,
			ServerTime:              protocol.NowRFC3339(s.Now()),
			Capabilities:            caps,
		}
		if s.Backend != nil {
			info := s.Backend.ProfileInfo()
			resp.WorkspaceProfile = &info
			resp.Git = snapshotGit(s.Backend.rootPath)
		}
		s.writeResponse(conn, header, protocol.OpcodeHelloResp, 0, resp)
	case protocol.OpcodeTokenExchangeReq:
		op = "token_exchange"
		if !state.helloDone {
			failed = true
			s.writeError(conn, header, protocol.ErrInvalidRequest, "hello required before token exchange", false, nil)
			return
		}
		req, err := transport.DecodePayload[protocol.TokenExchangeReq](payload)
		if err != nil {
			failed = true
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid token-exchange payload", false, nil)
			return
		}
		resp, err := s.exchangeAssertion(conn, req)
		if err != nil {
			failed = true
			state.authFailures++
			if state.authFailures >= 5 {
				state.blocked = true
			}
			s.writeError(conn, header, protocol.ErrAuthRequired, err.Error(), false, map[string]any{"operation": "TokenExchange"})
			return
		}
		state.authFailures = 0
		s.writeResponse(conn, header, protocol.OpcodeTokenExchangeResp, 0, resp)
	case protocol.OpcodeAuthReq:
		op = "auth"
		if !state.helloDone {
			failed = true
			s.writeError(conn, header, protocol.ErrInvalidRequest, "hello required before auth", false, nil)
			return
		}
		req, err := transport.DecodePayload[protocol.AuthReq](payload)
		if err != nil {
			failed = true
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid auth payload", false, nil)
			return
		}
		granted, ok := s.lookupToken(req.Token)
		if req.Scheme != "dev-token" || len(req.Token) > 4096 || !ok {
			failed = true
			state.authFailures++
			if state.authFailures >= 5 {
				state.blocked = true
			}
			s.writeError(conn, header, protocol.ErrAuthRequired, "authentication required", false, map[string]any{"operation": "Auth"})
			return
		}
		state.authFailures = 0
		state.authenticated = true
		state.principalID = granted.Principal
		state.readOnly = granted.ReadOnly
		display := "Developer"
		if granted.ReadOnly {
			display = "Reviewer"
		}
		resp := protocol.AuthResp{Authenticated: true, PrincipalID: state.principalID, DisplayName: display, GrantedFeature: protocol.DefaultCapabilities().Features}
		s.writeResponse(conn, header, protocol.OpcodeAuthResp, 0, resp)
	case protocol.OpcodeCreateSessionReq:
		op = "create_session"
		if !state.authenticated {
			failed = true
			s.writeError(conn, header, protocol.ErrAuthRequired, "authentication required", false, map[string]any{"operation": "CreateSession"})
			return
		}
		req, err := transport.DecodePayload[protocol.CreateSessionReq](payload)
		if err != nil {
			failed = true
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid create-session payload", false, nil)
			return
		}
		if req.ClientInstanceID == "" || len(req.ClientInstanceID) > 256 || len(req.MountName) > 256 {
			failed = true
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid client instance or mount name", false, nil)
			return
		}
		if len(req.ExtraIgnoreDirs) > 32 {
			failed = true
			s.writeError(conn, header, protocol.ErrInvalidRequest, "too many extra ignore directories", false, nil)
			return
		}
		if s.Backend != nil {
			s.Backend.AddIgnoreDirs(req.ExtraIgnoreDirs)
		}
		lease := req.RequestedLeaseSeconds
		if lease == 0 {
			lease = 30
		}
		if lease > 300 {
			lease = 300
		}
		now := s.Now()
		session := s.SessionManager.Create(state.principalID, req.ClientInstanceID, lease, now)
		state.sessionID = session.ID
		s.recordMount(session.ID, MountRecord{
			SessionID:        session.ID,
			Principal:        state.principalID,
			ClientInstanceID: req.ClientInstanceID,
			MountName:        req.MountName,
			RootPath:         s.RootPath,
			ReadOnly:         state.readOnly,
			MountedAt:        protocol.NowRFC3339(now),
		})
		resp := protocol.CreateSessionResp{SessionID: session.ID, LeaseSeconds: session.LeaseSeconds, ExpiresAt: protocol.NowRFC3339(session.ExpiresAt), State: session.State}
		s.writeResponse(conn, header, protocol.OpcodeCreateSessionResp, session.ID, resp)
	case protocol.OpcodeResumeSessionReq:
		op = "resume_session"
		if !state.helloDone || !state.authenticated {
			failed = true
			s.writeError(conn, header, protocol.ErrAuthRequired, "authentication required before resume", false, nil)
			return
		}
		req, err := transport.DecodePayload[protocol.ResumeSessionReq](payload)
		if err != nil {
			failed = true
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid resume-session payload", false, nil)
			return
		}
		now := s.Now()
		session, found, active, matched := s.SessionManager.Resume(req.SessionID, req.ClientInstanceID, now)
		if !found {
			failed = true
			s.writeError(conn, header, protocol.ErrSessionNotFound, "session not found", false, nil)
			return
		}
		if !matched {
			failed = true
			s.writeError(conn, header, protocol.ErrAccessDenied, "client instance mismatch", false, map[string]any{"operation": "ResumeSession"})
			return
		}
		if !active {
			failed = true
			s.writeError(conn, header, protocol.ErrSessionExpired, "session expired", false, nil)
			return
		}
		state.authenticated = true
		state.principalID = session.PrincipalID
		state.sessionID = session.ID
		resp := protocol.ResumeSessionResp{SessionID: session.ID, LeaseSeconds: session.LeaseSeconds, ExpiresAt: protocol.NowRFC3339(session.ExpiresAt), State: session.State}
		s.writeResponse(conn, header, protocol.OpcodeResumeSessionResp, session.ID, resp)
	case protocol.OpcodeHeartbeatReq:
		op = "heartbeat"
		if !state.authenticated || state.sessionID == 0 {
			failed = true
			s.writeError(conn, header, protocol.ErrAuthRequired, "active authenticated session required", false, nil)
			return
		}
		req, err := transport.DecodePayload[protocol.HeartbeatReq](payload)
		if err != nil {
			failed = true
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid heartbeat payload", false, nil)
			return
		}
		if req.SessionID != header.SessionID || req.SessionID != state.sessionID {
			failed = true
			s.writeError(conn, header, protocol.ErrAccessDenied, "session does not belong to this connection", false, nil)
			return
		}
		now := s.Now()
		session, found, active := s.SessionManager.Heartbeat(req.SessionID, now)
		if !found {
			failed = true
			s.writeError(conn, header, protocol.ErrSessionNotFound, "session not found", false, nil)
			return
		}
		if !active {
			failed = true
			s.writeError(conn, header, protocol.ErrSessionExpired, "session expired", false, nil)
			return
		}
		resp := protocol.HeartbeatResp{SessionID: session.ID, ServerTime: protocol.NowRFC3339(now), ExpiresAt: protocol.NowRFC3339(session.ExpiresAt), State: session.State}
		s.writeResponse(conn, header, protocol.OpcodeHeartbeatResp, session.ID, resp)
	default:
		s.writeError(conn, header, protocol.ErrUnsupportedOp, fmt.Sprintf("unsupported control opcode %d", header.Opcode), false, nil)
	}
}

func secureTokenEqual(provided, expected string) bool {
	providedHash := sha256.Sum256([]byte(provided))
	expectedHash := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(providedHash[:], expectedHash[:]) == 1
}

func (s *Server) dispatchMetadata(conn net.Conn, header protocol.Header, payload []byte) {
	switch header.Opcode {
	case protocol.OpcodeLookupReq:
		req, err := transport.DecodePayload[protocol.LookupReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid lookup payload", false, nil)
			return
		}
		entry, err := s.Backend.Lookup(req.ParentNodeID, req.Name)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeLookupResp, header.SessionID, protocol.LookupResp{Entry: entry})
	case protocol.OpcodeGetAttrReq:
		req, err := transport.DecodePayload[protocol.GetAttrReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid getattr payload", false, nil)
			return
		}
		entry, err := s.Backend.GetAttr(req.NodeID)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeGetAttrResp, header.SessionID, protocol.GetAttrResp{Entry: entry})
	case protocol.OpcodeOpenDirReq:
		req, err := transport.DecodePayload[protocol.OpenDirReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid opendir payload", false, nil)
			return
		}
		cursorID, err := s.Backend.OpenDirForSession(header.SessionID, req.NodeID)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeOpenDirResp, header.SessionID, protocol.OpenDirResp{DirCursorID: cursorID})
	case protocol.OpcodeReadDirReq:
		req, err := transport.DecodePayload[protocol.ReadDirReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid readdir payload", false, nil)
			return
		}
		if req.MaxEntries > maxDirEntries {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "max_entries exceeds limit", false, nil)
			return
		}
		resp, err := s.Backend.ReadDirForSession(header.SessionID, req.DirCursorID, req.Cookie, req.MaxEntries)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeReadDirResp, header.SessionID, resp)
	case protocol.OpcodeRenameReq:
		if s.denyReadOnly(conn, header) {
			return
		}
		req, err := transport.DecodePayload[protocol.RenameReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid rename payload", false, nil)
			return
		}
		sourceEntry, err := s.Backend.Lookup(req.SrcParentNodeID, req.SrcName)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		if _, err := s.Backend.nodeByID(req.DstParentNodeID); err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		srcRel, err := s.Backend.RelPathByNodeID(sourceEntry.NodeID)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		entry, err := s.Backend.RenamePath(req.SrcParentNodeID, req.SrcName, req.DstParentNodeID, req.DstName, req.ReplaceExisting)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		dstRel, err := s.Backend.RelPathByNodeID(entry.NodeID)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		srcRel = filepath.ToSlash(srcRel)
		dstRel = filepath.ToSlash(dstRel)
		s.appendEvent(protocol.WatchEvent{EventType: protocol.EventRenameFrom, NodeID: entry.NodeID, ParentNodeID: req.SrcParentNodeID, OldParentNodeID: req.SrcParentNodeID, Name: sourceEntry.Name, OldName: sourceEntry.Name, Path: srcRel, OldPath: srcRel})
		s.appendEvent(protocol.WatchEvent{EventType: protocol.EventRenameTo, NodeID: entry.NodeID, ParentNodeID: req.DstParentNodeID, OldParentNodeID: req.SrcParentNodeID, Name: entry.Name, OldName: sourceEntry.Name, Path: dstRel, OldPath: srcRel})
		s.Journal.MovePath(srcRel, dstRel)
		s.writeResponse(conn, header, protocol.OpcodeRenameResp, header.SessionID, protocol.RenameResp{Entry: entry})
	case protocol.OpcodeCloseDirReq:
		req, err := transport.DecodePayload[protocol.CloseDirReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid close-dir payload", false, nil)
			return
		}
		if err := s.Backend.CloseDirForSession(header.SessionID, req.DirCursorID); err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeCloseDirResp, header.SessionID, protocol.CloseDirResp{Closed: true})
	case protocol.OpcodeCreateDirReq:
		if s.denyReadOnly(conn, header) {
			return
		}
		req, err := transport.DecodePayload[protocol.CreateDirReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid create-dir payload", false, nil)
			return
		}
		entry, err := s.Backend.CreateDirectory(req.ParentNodeID, req.Name)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		relPath, _ := s.Backend.RelPathByNodeID(entry.NodeID)
		s.appendEvent(protocol.WatchEvent{EventType: protocol.EventCreate, NodeID: entry.NodeID, ParentNodeID: entry.ParentNodeID, Name: entry.Name, Path: filepath.ToSlash(relPath)})
		s.writeResponse(conn, header, protocol.OpcodeCreateDirResp, header.SessionID, protocol.CreateDirResp{Entry: entry})
	case protocol.OpcodeRemoveDirReq:
		if s.denyReadOnly(conn, header) {
			return
		}
		req, err := transport.DecodePayload[protocol.RemoveDirReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid remove-dir payload", false, nil)
			return
		}
		entry, err := s.Backend.Lookup(req.ParentNodeID, req.Name)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		if entry.FileType != protocol.FileTypeDirectory {
			s.writeBackendError(conn, header, errNotDir)
			return
		}
		relPath, _ := s.Backend.RelPathByNodeID(entry.NodeID)
		if err := s.Backend.RemoveDirectory(req.ParentNodeID, req.Name); err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		s.appendEvent(protocol.WatchEvent{EventType: protocol.EventDelete, NodeID: entry.NodeID, ParentNodeID: req.ParentNodeID, Name: entry.Name, Path: filepath.ToSlash(relPath)})
		s.writeResponse(conn, header, protocol.OpcodeRemoveDirResp, header.SessionID, protocol.RemoveDirResp{Removed: true})
	default:
		s.writeError(conn, header, protocol.ErrUnsupportedOp, fmt.Sprintf("unsupported metadata opcode %d", header.Opcode), false, nil)
	}
}

func (s *Server) dispatchData(conn net.Conn, header protocol.Header, payload []byte) {
	switch header.Opcode {
	case protocol.OpcodeOpenReq:
		req, err := transport.DecodePayload[protocol.OpenReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid open payload", false, nil)
			return
		}
		if req.Writable && s.denyReadOnly(conn, header) {
			return
		}
		if req.Truncate && !req.Writable {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "truncate requires writable open", false, nil)
			return
		}
		handleID, size, err := s.Backend.OpenFileForSession(header.SessionID, req.NodeID, req.Writable, req.Truncate)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		if req.Truncate {
			if snapshot, snapErr := s.Backend.HandleSnapshotForSession(header.SessionID, handleID); snapErr == nil && !snapshot.PathDetached {
				s.appendEvent(protocol.WatchEvent{EventType: protocol.EventContentChanged, NodeID: snapshot.NodeID, ParentNodeID: snapshot.ParentNodeID, Name: snapshot.Name, Path: filepath.ToSlash(snapshot.RelPath)})
			}
		}
		s.writeResponse(conn, header, protocol.OpcodeOpenResp, header.SessionID, protocol.OpenResp{HandleID: handleID, Size: size})
	case protocol.OpcodeCreateReq:
		if s.denyReadOnly(conn, header) {
			return
		}
		req, err := transport.DecodePayload[protocol.CreateReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid create payload", false, nil)
			return
		}
		entry, handleID, err := s.Backend.CreateFileForSession(header.SessionID, req.ParentNodeID, req.Name, req.Overwrite)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		relPath, _ := s.Backend.RelPathByNodeID(entry.NodeID)
		s.appendEvent(protocol.WatchEvent{EventType: protocol.EventCreate, NodeID: entry.NodeID, ParentNodeID: entry.ParentNodeID, Name: entry.Name, Path: relPath})
		s.writeResponse(conn, header, protocol.OpcodeCreateResp, header.SessionID, protocol.CreateResp{Entry: entry, HandleID: handleID})
	case protocol.OpcodeReadReq:
		req, err := transport.DecodeReadRequest(header, payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid read payload", false, nil)
			return
		}
		if req.Length > maxReadSize {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "read length exceeds limit", false, nil)
			return
		}
		data, eof, err := s.Backend.ReadFileForSession(header.SessionID, req.HandleID, req.Offset, req.Length)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeReadResp, header.SessionID, protocol.ReadResp{Data: data, EOF: eof, Offset: req.Offset})
	case protocol.OpcodeWriteReq:
		if s.denyReadOnly(conn, header) {
			return
		}
		req, err := transport.DecodeWriteRequest(header, payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid write payload", false, nil)
			return
		}
		if len(req.Data) > maxWriteSize {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "write payload exceeds limit", false, nil)
			return
		}
		written, newSize, err := s.Backend.WriteFileForSession(header.SessionID, req.HandleID, req.Offset, req.Data)
		if written > 0 {
			if snapshot, snapErr := s.Backend.HandleSnapshotForSession(header.SessionID, req.HandleID); snapErr == nil && !snapshot.PathDetached {
				s.appendEvent(protocol.WatchEvent{EventType: protocol.EventContentChanged, NodeID: snapshot.NodeID, ParentNodeID: snapshot.ParentNodeID, Name: snapshot.Name, Path: filepath.ToSlash(snapshot.RelPath)})
			}
		}
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeWriteResp, header.SessionID, protocol.WriteResp{BytesWritten: written, NewSize: newSize})
	case protocol.OpcodeFlushReq:
		req, err := transport.DecodePayload[protocol.FlushReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid flush payload", false, nil)
			return
		}
		if err := s.Backend.FlushHandleForSession(header.SessionID, req.HandleID); err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeFlushResp, header.SessionID, protocol.FlushResp{Flushed: true})
	case protocol.OpcodeTruncateReq:
		if s.denyReadOnly(conn, header) {
			return
		}
		req, err := transport.DecodePayload[protocol.TruncateReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid truncate payload", false, nil)
			return
		}
		if req.Size < 0 {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "truncate size must be non-negative", false, nil)
			return
		}
		snapshot, err := s.Backend.HandleSnapshotForSession(header.SessionID, req.HandleID)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		size, err := s.Backend.TruncateHandleForSession(header.SessionID, req.HandleID, req.Size)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		if !snapshot.PathDetached {
			s.appendEvent(protocol.WatchEvent{EventType: protocol.EventContentChanged, NodeID: snapshot.NodeID, ParentNodeID: snapshot.ParentNodeID, Name: snapshot.Name, Path: filepath.ToSlash(snapshot.RelPath)})
		}
		s.writeResponse(conn, header, protocol.OpcodeTruncateResp, header.SessionID, protocol.TruncateResp{Size: size})
	case protocol.OpcodeSetDeleteOnCloseReq:
		if s.denyReadOnly(conn, header) {
			return
		}
		req, err := transport.DecodePayload[protocol.SetDeleteOnCloseReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid delete-on-close payload", false, nil)
			return
		}
		if err := s.Backend.SetDeleteOnCloseForSession(header.SessionID, req.HandleID, req.DeleteOnClose); err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeSetDeleteOnCloseResp, header.SessionID, protocol.SetDeleteOnCloseResp{DeleteOnClose: req.DeleteOnClose})
	case protocol.OpcodeCloseReq:
		req, err := transport.DecodePayload[protocol.CloseReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid close payload", false, nil)
			return
		}
		snapshot, snapErr := s.Backend.HandleSnapshotForSession(header.SessionID, req.HandleID)
		deleted, err := s.Backend.closeHandleForSession(header.SessionID, req.HandleID)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		if snapErr == nil && deleted {
			s.appendEvent(protocol.WatchEvent{EventType: protocol.EventDelete, NodeID: snapshot.NodeID, ParentNodeID: snapshot.ParentNodeID, Name: snapshot.Name, Path: filepath.ToSlash(snapshot.RelPath)})
		}
		s.writeResponse(conn, header, protocol.OpcodeCloseResp, header.SessionID, protocol.CloseResp{Closed: true})
	default:
		s.writeError(conn, header, protocol.ErrUnsupportedOp, fmt.Sprintf("unsupported data opcode %d", header.Opcode), false, nil)
	}
}

func (s *Server) dispatchEvents(conn net.Conn, header protocol.Header, payload []byte) {
	switch header.Opcode {
	case protocol.OpcodeSubscribeReq:
		req, err := transport.DecodePayload[protocol.SubscribeReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid subscribe payload", false, nil)
			return
		}
		watchID, startSeq, err := s.Journal.SubscribeForSession(header.SessionID, req.NodeID, req.Recursive)
		if err != nil {
			s.writeBackendError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeSubscribeResp, header.SessionID, protocol.SubscribeResp{WatchID: watchID, StartSeq: startSeq})
	case protocol.OpcodePollEventsReq:
		req, err := transport.DecodePayload[protocol.PollEventsReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid poll events payload", false, nil)
			return
		}
		if req.MaxEvents > maxDirEntries {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "max_events exceeds limit", false, nil)
			return
		}
		wait := time.Duration(req.WaitMS) * time.Millisecond
		if wait > 30*time.Second {
			wait = 30 * time.Second
		}
		var resp protocol.PollEventsResp
		if wait > 0 {
			resp, err = s.Journal.PollWait(header.SessionID, req.WatchID, req.AfterSeq, req.MaxEvents, wait)
		} else {
			resp, err = s.Journal.PollForSession(header.SessionID, req.WatchID, req.AfterSeq, req.MaxEvents)
		}
		if err != nil {
			s.writeWatchError(conn, header, err)
			return
		}
		for i := range resp.Events {
			resp.Events[i].WatchID = req.WatchID
		}
		s.writeResponse(conn, header, protocol.OpcodePollEventsResp, header.SessionID, resp)
	case protocol.OpcodeAckEventsReq:
		req, err := transport.DecodePayload[protocol.AckEventsReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid ack events payload", false, nil)
			return
		}
		acked, err := s.Journal.AckForSession(header.SessionID, req.WatchID, req.EventSeq)
		if err != nil {
			s.writeWatchError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeAckEventsResp, header.SessionID, protocol.AckEventsResp{WatchID: req.WatchID, AckedSeq: acked})
	case protocol.OpcodeResyncReq:
		req, err := transport.DecodePayload[protocol.ResyncReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid resync payload", false, nil)
			return
		}
		resp, err := s.Journal.ResyncForSession(header.SessionID, req.WatchID)
		if err != nil {
			s.writeWatchError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeResyncResp, header.SessionID, resp)
	case protocol.OpcodeUnsubscribeReq:
		req, err := transport.DecodePayload[protocol.UnsubscribeReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid unsubscribe payload", false, nil)
			return
		}
		if err := s.Journal.UnsubscribeForSession(header.SessionID, req.WatchID); err != nil {
			s.writeWatchError(conn, header, err)
			return
		}
		s.writeResponse(conn, header, protocol.OpcodeUnsubscribeResp, header.SessionID, protocol.UnsubscribeResp{Unsubscribed: true})
	default:
		s.writeError(conn, header, protocol.ErrUnsupportedOp, fmt.Sprintf("unsupported events opcode %d", header.Opcode), false, nil)
	}
}

func (s *Server) dispatchRecovery(conn net.Conn, header protocol.Header, payload []byte) {
	switch header.Opcode {
	case protocol.OpcodeRecoverHandlesReq:
		req, err := transport.DecodePayload[protocol.RecoverHandlesReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid recover handles payload", false, nil)
			return
		}
		if len(req.Handles) > maxRecoveryItems {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "too many handles to recover", false, nil)
			return
		}
		results := make([]protocol.RecoverHandleResult, 0, len(req.Handles))
		for _, spec := range req.Handles {
			handleID, size, err := s.Backend.RecoverFileHandleForSession(header.SessionID, spec.PreviousHandleID, spec.NodeID, spec.Writable, spec.DeleteOnClose)
			result := protocol.RecoverHandleResult{PreviousHandleID: spec.PreviousHandleID, NodeID: spec.NodeID, HandleID: handleID, Size: size, DeleteOnClose: spec.DeleteOnClose}
			if err != nil {
				result.Error = string(protocolErrorCodeForBackend(err))
			}
			results = append(results, result)
		}
		s.writeResponse(conn, header, protocol.OpcodeRecoverHandlesResp, header.SessionID, protocol.RecoverHandlesResp{Handles: results})
	case protocol.OpcodeRevalidateReq:
		req, err := transport.DecodePayload[protocol.RevalidateReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid revalidate payload", false, nil)
			return
		}
		if len(req.NodeIDs) > maxRecoveryItems {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "too many nodes to revalidate", false, nil)
			return
		}
		entries := s.Backend.revalidateNodes(req.NodeIDs)
		s.writeResponse(conn, header, protocol.OpcodeRevalidateResp, header.SessionID, protocol.RevalidateResp{Entries: entries})
	case protocol.OpcodeResubscribeReq:
		req, err := transport.DecodePayload[protocol.ResubscribeReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid resubscribe payload", false, nil)
			return
		}
		if len(req.Watches) > maxRecoveryItems {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "too many watches to resubscribe", false, nil)
			return
		}
		results, err := s.Journal.ResubscribeForSession(header.SessionID, req.Watches)
		if err != nil {
			s.writeError(conn, header, protocol.ErrRecoveryFailed, err.Error(), false, nil)
			return
		}
		for i := range results {
			if results[i].Error != "" {
				results[i].Error = string(protocol.ErrRecoveryFailed)
			}
		}
		s.writeResponse(conn, header, protocol.OpcodeResubscribeResp, header.SessionID, protocol.ResubscribeResp{Watches: results})
	case protocol.OpcodeRecoverDirCursorsReq:
		req, err := transport.DecodePayload[protocol.RecoverDirCursorsReq](payload)
		if err != nil {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "invalid recover directory cursors payload", false, nil)
			return
		}
		if len(req.Cursors) > maxRecoveryItems {
			s.writeError(conn, header, protocol.ErrInvalidRequest, "too many directory cursors to recover", false, nil)
			return
		}
		results := make([]protocol.RecoverDirCursorResult, 0, len(req.Cursors))
		for _, spec := range req.Cursors {
			cursorID, err := s.Backend.RecoverDirCursorForSession(header.SessionID, spec.PreviousDirCursorID, spec.NodeID)
			result := protocol.RecoverDirCursorResult{
				PreviousDirCursorID: spec.PreviousDirCursorID,
				DirCursorID:         cursorID,
				NodeID:              spec.NodeID,
			}
			if err != nil {
				result.Error = string(protocolErrorCodeForBackend(err))
			}
			results = append(results, result)
		}
		s.writeResponse(conn, header, protocol.OpcodeRecoverDirCursorsResp, header.SessionID, protocol.RecoverDirCursorsResp{Cursors: results})
	default:
		s.writeError(conn, header, protocol.ErrUnsupportedOp, fmt.Sprintf("unsupported recovery opcode %d", header.Opcode), false, nil)
	}
}

func (s *Server) requireActiveSession(conn net.Conn, state *connectionState, header protocol.Header) *sessionRecord {
	if state == nil || !state.authenticated {
		s.writeError(conn, header, protocol.ErrAuthRequired, "authenticated session required", false, nil)
		return nil
	}
	if state.sessionID == 0 {
		s.writeError(conn, header, protocol.ErrSessionNotFound, "active session required", false, nil)
		return nil
	}
	if header.SessionID != state.sessionID {
		s.writeError(conn, header, protocol.ErrAccessDenied, "session does not belong to this connection", false, nil)
		return nil
	}
	session, active := s.SessionManager.beginRequest(header.SessionID, s.Now())
	if session == nil {
		s.writeError(conn, header, protocol.ErrSessionNotFound, "session not found", false, nil)
		return nil
	}
	if !active {
		s.writeError(conn, header, protocol.ErrSessionExpired, "session expired", false, nil)
		return nil
	}
	if session.PrincipalID != state.principalID {
		session.inFlight.Add(-1)
		s.writeError(conn, header, protocol.ErrAccessDenied, "session principal mismatch", false, nil)
		return nil
	}
	return session
}

func (s *Server) audit(category, action, outcome string, requestID, sessionID uint64, path string, details map[string]any) error {
	if s == nil || s.Audit == nil {
		return nil
	}
	return s.Audit.Log(AuditRecord{Category: category, Action: action, Outcome: outcome, RequestID: requestID, SessionID: sessionID, Path: path, Details: details})
}

func (s *Server) writeResponse(conn net.Conn, reqHeader protocol.Header, opcode protocol.Opcode, sessionID uint64, payload any) {
	header := protocol.Header{Channel: reqHeader.Channel, Opcode: opcode, Flags: protocol.FlagResponse, RequestID: reqHeader.RequestID, SessionID: sessionID}
	if opcode == protocol.OpcodeReadResp && reqHeader.Flags&protocol.FlagBinary != 0 {
		header.Flags |= protocol.FlagBinary
	}
	frame, err := transport.PrepareFrame(header, payload)
	if err != nil {
		log.Printf("encode response failed: %v", err)
		s.auditResponse(reqHeader, "error", map[string]any{"stage": "encode_response"})
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(serverWriteTimeout))
	if err := frame.Send(conn); err != nil {
		log.Printf("write response failed: %v", err)
		s.auditResponse(reqHeader, "error", map[string]any{"stage": "write_response"})
		return
	}
	s.auditResponse(reqHeader, "success", map[string]any{"response_opcode": uint8(opcode)})
}

func (s *Server) writeError(conn net.Conn, reqHeader protocol.Header, code protocol.ErrorCode, message string, retryable bool, details map[string]any) {
	s.errorResponses.Add(1)
	header := protocol.Header{Channel: reqHeader.Channel, Opcode: protocol.OpcodeErrorResp, Flags: protocol.FlagResponse | protocol.FlagError, RequestID: reqHeader.RequestID, SessionID: reqHeader.SessionID}
	frame, err := transport.PrepareFrame(header, protocol.ErrorResp{Code: code, Message: message, Retryable: retryable, Details: details})
	if err != nil {
		log.Printf("encode error response failed: %v", err)
		s.auditResponse(reqHeader, "error", map[string]any{"error_code": code, "stage": "encode_error"})
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(serverWriteTimeout))
	if err := frame.Send(conn); err != nil {
		log.Printf("write error response failed: %v", err)
		s.auditResponse(reqHeader, "error", map[string]any{"error_code": code, "stage": "write_error"})
		return
	}
	s.auditResponse(reqHeader, "denied", map[string]any{"error_code": code, "retryable": retryable})
}

func (s *Server) auditResponse(header protocol.Header, outcome string, details map[string]any) {
	if details == nil {
		details = make(map[string]any)
	}
	details["channel"] = uint8(header.Channel)
	details["request_opcode"] = uint8(header.Opcode)
	if err := s.audit("request", "response", outcome, header.RequestID, header.SessionID, "", details); err != nil {
		log.Printf("write audit record: %v", err)
	}
}

func (s *Server) writeBackendError(conn net.Conn, reqHeader protocol.Header, err error) {
	switch {
	case errors.Is(err, os.ErrNotExist):
		s.writeError(conn, reqHeader, protocol.ErrNotFound, "not found", false, nil)
	case errors.Is(err, errAlreadyExists) || errors.Is(err, os.ErrExist):
		s.writeError(conn, reqHeader, protocol.ErrAlreadyExists, "already exists", false, nil)
	case errors.Is(err, errInvalidHandle):
		s.writeError(conn, reqHeader, protocol.ErrInvalidHandle, "invalid handle", false, nil)
	case errors.Is(err, errAccessDenied):
		s.writeError(conn, reqHeader, protocol.ErrAccessDenied, "access denied", false, nil)
	case isNotDir(err):
		s.writeError(conn, reqHeader, protocol.ErrNotDir, "not a directory", false, nil)
	case isDir(err):
		s.writeError(conn, reqHeader, protocol.ErrIsDir, "is a directory", false, nil)
	case errors.Is(err, errDirectoryNotEmpty):
		s.writeError(conn, reqHeader, protocol.ErrDirectoryNotEmpty, "directory not empty", false, nil)
	default:
		log.Printf("backend error request_id=%d: %v", reqHeader.RequestID, err)
		s.writeError(conn, reqHeader, protocol.ErrInternal, "internal server error", false, nil)
	}
}

func protocolErrorCodeForBackend(err error) protocol.ErrorCode {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return protocol.ErrNotFound
	case errors.Is(err, errAlreadyExists) || errors.Is(err, os.ErrExist):
		return protocol.ErrAlreadyExists
	case errors.Is(err, errInvalidHandle):
		return protocol.ErrInvalidHandle
	case errors.Is(err, errAccessDenied):
		return protocol.ErrAccessDenied
	case isNotDir(err):
		return protocol.ErrNotDir
	case isDir(err):
		return protocol.ErrIsDir
	case errors.Is(err, errDirectoryNotEmpty):
		return protocol.ErrDirectoryNotEmpty
	default:
		return protocol.ErrInternal
	}
}

func (s *Server) writeWatchError(conn net.Conn, reqHeader protocol.Header, err error) {
	if err != nil && err.Error() == "watch not found" {
		s.writeError(conn, reqHeader, protocol.ErrWatchNotFound, "watch not found", false, nil)
		return
	}
	s.writeBackendError(conn, reqHeader, err)
}
