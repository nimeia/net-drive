package protocol

import "time"

const (
	Magic                  = "DMNT"
	Version          uint8 = 1
	HeaderLength           = 32
	MaxRecoveryItems       = 1024
)

type Channel uint8

const (
	ChannelControl  Channel = 1
	ChannelMetadata Channel = 2
	ChannelData     Channel = 3
	ChannelEvents   Channel = 4
	ChannelRecovery Channel = 5
)

type Opcode uint8

const (
	OpcodeHelloReq          Opcode = 1
	OpcodeHelloResp         Opcode = 2
	OpcodeAuthReq           Opcode = 3
	OpcodeAuthResp          Opcode = 4
	OpcodeCreateSessionReq  Opcode = 5
	OpcodeCreateSessionResp Opcode = 6
	OpcodeResumeSessionReq  Opcode = 7
	OpcodeResumeSessionResp Opcode = 8
	OpcodeHeartbeatReq      Opcode = 9
	OpcodeHeartbeatResp     Opcode = 10
	OpcodeErrorResp         Opcode = 11
	OpcodeTokenExchangeReq  Opcode = 12
	OpcodeTokenExchangeResp Opcode = 13

	OpcodeLookupReq     Opcode = 20
	OpcodeLookupResp    Opcode = 21
	OpcodeGetAttrReq    Opcode = 22
	OpcodeGetAttrResp   Opcode = 23
	OpcodeOpenDirReq    Opcode = 24
	OpcodeOpenDirResp   Opcode = 25
	OpcodeReadDirReq    Opcode = 26
	OpcodeReadDirResp   Opcode = 27
	OpcodeRenameReq     Opcode = 28
	OpcodeRenameResp    Opcode = 29
	OpcodeCloseDirReq   Opcode = 30
	OpcodeCloseDirResp  Opcode = 31
	OpcodeCreateDirReq  Opcode = 32
	OpcodeCreateDirResp Opcode = 33
	OpcodeRemoveDirReq  Opcode = 34
	OpcodeRemoveDirResp Opcode = 35

	OpcodeOpenReq              Opcode = 40
	OpcodeOpenResp             Opcode = 41
	OpcodeCreateReq            Opcode = 42
	OpcodeCreateResp           Opcode = 43
	OpcodeReadReq              Opcode = 44
	OpcodeReadResp             Opcode = 45
	OpcodeWriteReq             Opcode = 46
	OpcodeWriteResp            Opcode = 47
	OpcodeFlushReq             Opcode = 48
	OpcodeFlushResp            Opcode = 49
	OpcodeTruncateReq          Opcode = 50
	OpcodeTruncateResp         Opcode = 51
	OpcodeSetDeleteOnCloseReq  Opcode = 52
	OpcodeSetDeleteOnCloseResp Opcode = 53
	OpcodeCloseReq             Opcode = 54
	OpcodeCloseResp            Opcode = 55

	OpcodeSubscribeReq    Opcode = 60
	OpcodeSubscribeResp   Opcode = 61
	OpcodePollEventsReq   Opcode = 62
	OpcodePollEventsResp  Opcode = 63
	OpcodeAckEventsReq    Opcode = 64
	OpcodeAckEventsResp   Opcode = 65
	OpcodeResyncReq       Opcode = 66
	OpcodeResyncResp      Opcode = 67
	OpcodeUnsubscribeReq  Opcode = 68
	OpcodeUnsubscribeResp Opcode = 69

	OpcodeRecoverHandlesReq     Opcode = 70
	OpcodeRecoverHandlesResp    Opcode = 71
	OpcodeRevalidateReq         Opcode = 72
	OpcodeRevalidateResp        Opcode = 73
	OpcodeResubscribeReq        Opcode = 74
	OpcodeResubscribeResp       Opcode = 75
	OpcodeRecoverDirCursorsReq  Opcode = 76
	OpcodeRecoverDirCursorsResp Opcode = 77
)

const (
	FlagRequest uint32 = 1 << iota
	FlagResponse
	FlagError
	FlagAckRequired
	FlagReplay
	FlagCompressed
	FlagBinary
)

// FeatureBinaryData enables fixed-width big-endian read/write messages on
// channel Data. JSON remains the default, including for all error responses.
const FeatureBinaryData = "binary-data-v1"

// FeatureEventsWait lets PollEvents block until an event or timeout.
const FeatureEventsWait = "events-wait-v1"

// FeatureTokenExchange issues a short-lived mount token from a bootstrap
// secret, an enterprise JWT, or a verified TLS client certificate.
const FeatureTokenExchange = "token-exchange-v1"

const (
	GrantBootstrap         = "bootstrap"
	GrantJWTBearer         = "jwt-bearer"
	GrantClientCertificate = "client-certificate"
)

type Header struct {
	Magic         [4]byte
	Version       uint8
	HeaderLength  uint8
	Channel       Channel
	Opcode        Opcode
	Flags         uint32
	RequestID     uint64
	SessionID     uint64
	PayloadLength uint32
}

type CapabilitySet struct {
	Transport []string `json:"transport"`
	Channels  []string `json:"channels"`
	Features  []string `json:"features"`
}

type HelloReq struct {
	ClientName                string        `json:"client_name"`
	ClientVersion             string        `json:"client_version"`
	SupportedProtocolVersions []uint8       `json:"supported_protocol_versions"`
	Capabilities              CapabilitySet `json:"capabilities"`
}

type HelloResp struct {
	ServerName              string            `json:"server_name"`
	ServerVersion           string            `json:"server_version"`
	SelectedProtocolVersion uint8             `json:"selected_protocol_version"`
	ServerTime              string            `json:"server_time"`
	Capabilities            CapabilitySet     `json:"capabilities"`
	WorkspaceProfile        *WorkspaceProfile `json:"workspace_profile,omitempty"`
	Git                     *GitHint          `json:"git,omitempty"`
}

// WorkspaceProfile is the inferred ignore/hot directory set for a workspace.
type WorkspaceProfile struct {
	IgnoreDirs []string `json:"ignore_dirs,omitempty"`
	HotDirs    []string `json:"hot_dirs,omitempty"`
}

// GitHint is a read-only view of the server workspace .git, if present.
type GitHint struct {
	Present bool   `json:"present"`
	Branch  string `json:"branch,omitempty"`
	Head    string `json:"head,omitempty"`
}

type AuthReq struct {
	Scheme string `json:"scheme"`
	Token  string `json:"token"`
}

type TokenExchangeReq struct {
	GrantType string `json:"grant_type"`
	Assertion string `json:"assertion,omitempty"`
}

type TokenExchangeResp struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
	Principal string `json:"principal"`
	ReadOnly  bool   `json:"read_only"`
}

type AuthResp struct {
	Authenticated  bool     `json:"authenticated"`
	PrincipalID    string   `json:"principal_id,omitempty"`
	DisplayName    string   `json:"display_name,omitempty"`
	GrantedFeature []string `json:"granted_features"`
}

type CreateSessionReq struct {
	ClientInstanceID      string   `json:"client_instance_id"`
	RequestedLeaseSeconds uint32   `json:"requested_lease_seconds"`
	MountName             string   `json:"mount_name,omitempty"`
	ExtraIgnoreDirs       []string `json:"extra_ignore_dirs,omitempty"`
}

type CreateSessionResp struct {
	SessionID    uint64 `json:"session_id"`
	LeaseSeconds uint32 `json:"lease_seconds"`
	ExpiresAt    string `json:"expires_at"`
	State        string `json:"state"`
}

type ResumeSessionReq struct {
	SessionID           uint64 `json:"session_id"`
	ClientInstanceID    string `json:"client_instance_id"`
	LastKnownServerTime string `json:"last_known_server_time,omitempty"`
}

type ResumeSessionResp struct {
	SessionID    uint64 `json:"session_id"`
	LeaseSeconds uint32 `json:"lease_seconds"`
	ExpiresAt    string `json:"expires_at"`
	State        string `json:"state"`
}

type HeartbeatReq struct {
	SessionID  uint64 `json:"session_id"`
	ClientTime string `json:"client_time"`
}

type HeartbeatResp struct {
	SessionID  uint64 `json:"session_id"`
	ServerTime string `json:"server_time"`
	ExpiresAt  string `json:"expires_at"`
	State      string `json:"state"`
}

type FileType string

const (
	FileTypeFile      FileType = "file"
	FileTypeDirectory FileType = "directory"
)

type NodeInfo struct {
	NodeID       uint64   `json:"node_id"`
	ParentNodeID uint64   `json:"parent_node_id"`
	Name         string   `json:"name"`
	FileType     FileType `json:"file_type"`
	Size         int64    `json:"size"`
	Mode         uint32   `json:"mode"`
	ModTime      string   `json:"mod_time"`
}

type LookupReq struct {
	ParentNodeID uint64 `json:"parent_node_id"`
	Name         string `json:"name"`
}

type LookupResp struct {
	Entry NodeInfo `json:"entry"`
}

type GetAttrReq struct {
	NodeID uint64 `json:"node_id"`
}

type GetAttrResp struct {
	Entry NodeInfo `json:"entry"`
}

type OpenDirReq struct {
	NodeID uint64 `json:"node_id"`
}

type OpenDirResp struct {
	DirCursorID uint64 `json:"dir_cursor_id"`
}

type DirEntry struct {
	NodeID   uint64   `json:"node_id"`
	Name     string   `json:"name"`
	FileType FileType `json:"file_type"`
	Size     int64    `json:"size"`
	Mode     uint32   `json:"mode"`
	ModTime  string   `json:"mod_time"`
}

type ReadDirReq struct {
	DirCursorID uint64 `json:"dir_cursor_id"`
	Cookie      uint64 `json:"cookie"`
	MaxEntries  uint32 `json:"max_entries"`
}

type ReadDirResp struct {
	Entries    []DirEntry `json:"entries"`
	NextCookie uint64     `json:"next_cookie"`
	EOF        bool       `json:"eof"`
}

type RenameReq struct {
	SrcParentNodeID uint64 `json:"src_parent_node_id"`
	SrcName         string `json:"src_name"`
	DstParentNodeID uint64 `json:"dst_parent_node_id"`
	DstName         string `json:"dst_name"`
	ReplaceExisting bool   `json:"replace_existing"`
}

type RenameResp struct {
	Entry NodeInfo `json:"entry"`
}

type CloseDirReq struct {
	DirCursorID uint64 `json:"dir_cursor_id"`
}

type CloseDirResp struct {
	Closed bool `json:"closed"`
}

type CreateDirReq struct {
	ParentNodeID uint64 `json:"parent_node_id"`
	Name         string `json:"name"`
}

type CreateDirResp struct {
	Entry NodeInfo `json:"entry"`
}

type RemoveDirReq struct {
	ParentNodeID uint64 `json:"parent_node_id"`
	Name         string `json:"name"`
}

type RemoveDirResp struct {
	Removed bool `json:"removed"`
}

type OpenReq struct {
	NodeID   uint64 `json:"node_id"`
	Writable bool   `json:"writable"`
	Truncate bool   `json:"truncate"`
}

type OpenResp struct {
	HandleID uint64 `json:"handle_id"`
	Size     int64  `json:"size"`
}

type CreateReq struct {
	ParentNodeID uint64 `json:"parent_node_id"`
	Name         string `json:"name"`
	Overwrite    bool   `json:"overwrite"`
}

type CreateResp struct {
	Entry    NodeInfo `json:"entry"`
	HandleID uint64   `json:"handle_id"`
}

type ReadReq struct {
	HandleID uint64 `json:"handle_id"`
	Offset   int64  `json:"offset"`
	Length   uint32 `json:"length"`
}

type ReadResp struct {
	Data   []byte `json:"data"`
	EOF    bool   `json:"eof"`
	Offset int64  `json:"offset"`
}

type WriteReq struct {
	HandleID uint64 `json:"handle_id"`
	Offset   int64  `json:"offset"`
	Data     []byte `json:"data"`
}

type WriteResp struct {
	BytesWritten int   `json:"bytes_written"`
	NewSize      int64 `json:"new_size"`
}

type FlushReq struct {
	HandleID uint64 `json:"handle_id"`
}

type FlushResp struct {
	Flushed bool `json:"flushed"`
}

type TruncateReq struct {
	HandleID uint64 `json:"handle_id"`
	Size     int64  `json:"size"`
}

type TruncateResp struct {
	Size int64 `json:"size"`
}

type SetDeleteOnCloseReq struct {
	HandleID      uint64 `json:"handle_id"`
	DeleteOnClose bool   `json:"delete_on_close"`
}

type SetDeleteOnCloseResp struct {
	DeleteOnClose bool `json:"delete_on_close"`
}

type CloseReq struct {
	HandleID uint64 `json:"handle_id"`
}

type CloseResp struct {
	Closed bool `json:"closed"`
}

type EventType string

const (
	EventCreate         EventType = "create"
	EventDelete         EventType = "delete"
	EventContentChanged EventType = "content_changed"
	EventMetaChanged    EventType = "meta_changed"
	EventRenameFrom     EventType = "rename_from"
	EventRenameTo       EventType = "rename_to"
)

type SubscribeReq struct {
	NodeID     uint64 `json:"node_id"`
	Recursive  bool   `json:"recursive"`
	BufferHint uint32 `json:"buffer_hint,omitempty"`
}

type SubscribeResp struct {
	WatchID  uint64 `json:"watch_id"`
	StartSeq uint64 `json:"start_seq"`
}

type WatchEvent struct {
	EventSeq        uint64    `json:"event_seq"`
	EventTime       string    `json:"event_time"`
	WatchID         uint64    `json:"watch_id,omitempty"`
	EventType       EventType `json:"event_type"`
	NodeID          uint64    `json:"node_id"`
	ParentNodeID    uint64    `json:"parent_node_id"`
	OldParentNodeID uint64    `json:"old_parent_node_id,omitempty"`
	Name            string    `json:"name,omitempty"`
	OldName         string    `json:"old_name,omitempty"`
	Path            string    `json:"path,omitempty"`
	OldPath         string    `json:"old_path,omitempty"`
}

type PollEventsReq struct {
	WatchID   uint64 `json:"watch_id"`
	AfterSeq  uint64 `json:"after_seq"`
	MaxEvents uint32 `json:"max_events"`
	WaitMS    uint32 `json:"wait_ms,omitempty"`
}

type PollEventsResp struct {
	Events      []WatchEvent `json:"events"`
	LatestSeq   uint64       `json:"latest_seq"`
	Overflow    bool         `json:"overflow"`
	NeedsResync bool         `json:"needs_resync"`
	AckedSeq    uint64       `json:"acked_seq"`
}

type AckEventsReq struct {
	WatchID  uint64 `json:"watch_id"`
	EventSeq uint64 `json:"event_seq"`
}

type AckEventsResp struct {
	WatchID  uint64 `json:"watch_id"`
	AckedSeq uint64 `json:"acked_seq"`
}

type SnapshotEntry struct {
	RelativePath string   `json:"relative_path"`
	Entry        NodeInfo `json:"entry"`
}

type ResyncReq struct {
	WatchID uint64 `json:"watch_id"`
}

type ResyncResp struct {
	WatchID     uint64          `json:"watch_id"`
	SnapshotSeq uint64          `json:"snapshot_seq"`
	Entries     []SnapshotEntry `json:"entries"`
}

type UnsubscribeReq struct {
	WatchID uint64 `json:"watch_id"`
}

type UnsubscribeResp struct {
	Unsubscribed bool `json:"unsubscribed"`
}

type RecoverHandleSpec struct {
	PreviousHandleID uint64 `json:"previous_handle_id,omitempty"`
	NodeID           uint64 `json:"node_id"`
	Writable         bool   `json:"writable"`
	DeleteOnClose    bool   `json:"delete_on_close,omitempty"`
}

type RecoverHandlesReq struct {
	Handles []RecoverHandleSpec `json:"handles"`
}

type RecoverHandleResult struct {
	PreviousHandleID uint64 `json:"previous_handle_id,omitempty"`
	HandleID         uint64 `json:"handle_id,omitempty"`
	NodeID           uint64 `json:"node_id"`
	Size             int64  `json:"size,omitempty"`
	DeleteOnClose    bool   `json:"delete_on_close,omitempty"`
	Error            string `json:"error,omitempty"`
}

type RecoverHandlesResp struct {
	Handles []RecoverHandleResult `json:"handles"`
}

type RevalidateReq struct {
	NodeIDs []uint64 `json:"node_ids"`
}

type RevalidateEntry struct {
	NodeID uint64   `json:"node_id"`
	Exists bool     `json:"exists"`
	Entry  NodeInfo `json:"entry,omitempty"`
	Error  string   `json:"error,omitempty"`
}

type RevalidateResp struct {
	Entries []RevalidateEntry `json:"entries"`
}

type ResubscribeSpec struct {
	PreviousWatchID uint64 `json:"previous_watch_id,omitempty"`
	NodeID          uint64 `json:"node_id"`
	Recursive       bool   `json:"recursive"`
	AfterSeq        uint64 `json:"after_seq,omitempty"`
}

type ResubscribeResult struct {
	PreviousWatchID uint64 `json:"previous_watch_id,omitempty"`
	WatchID         uint64 `json:"watch_id,omitempty"`
	StartSeq        uint64 `json:"start_seq"`
	AckedSeq        uint64 `json:"acked_seq,omitempty"`
	Error           string `json:"error,omitempty"`
}

type ResubscribeReq struct {
	Watches []ResubscribeSpec `json:"watches"`
}

type ResubscribeResp struct {
	Watches []ResubscribeResult `json:"watches"`
}

type RecoverDirCursorSpec struct {
	PreviousDirCursorID uint64 `json:"previous_dir_cursor_id"`
	NodeID              uint64 `json:"node_id"`
}

type RecoverDirCursorsReq struct {
	Cursors []RecoverDirCursorSpec `json:"cursors"`
}

type RecoverDirCursorResult struct {
	PreviousDirCursorID uint64 `json:"previous_dir_cursor_id"`
	DirCursorID         uint64 `json:"dir_cursor_id,omitempty"`
	NodeID              uint64 `json:"node_id"`
	Error               string `json:"error,omitempty"`
}

type RecoverDirCursorsResp struct {
	Cursors []RecoverDirCursorResult `json:"cursors"`
}

type ErrorCode string

const (
	ErrInvalidRequest     ErrorCode = "ERR_INVALID_REQUEST"
	ErrUnsupportedVersion ErrorCode = "ERR_UNSUPPORTED_VERSION"
	ErrUnsupportedOp      ErrorCode = "ERR_UNSUPPORTED_OPERATION"
	ErrAuthRequired       ErrorCode = "ERR_AUTH_REQUIRED"
	ErrSessionExpired     ErrorCode = "ERR_SESSION_EXPIRED"
	ErrSessionNotFound    ErrorCode = "ERR_SESSION_NOT_FOUND"
	ErrCapabilityMismatch ErrorCode = "ERR_CAPABILITY_MISMATCH"
	ErrNotFound           ErrorCode = "ERR_NOT_FOUND"
	ErrAlreadyExists      ErrorCode = "ERR_ALREADY_EXISTS"
	ErrNotDir             ErrorCode = "ERR_NOT_DIR"
	ErrIsDir              ErrorCode = "ERR_IS_DIR"
	ErrDirectoryNotEmpty  ErrorCode = "ERR_DIRECTORY_NOT_EMPTY"
	ErrInvalidHandle      ErrorCode = "ERR_INVALID_HANDLE"
	ErrAccessDenied       ErrorCode = "ERR_ACCESS_DENIED"
	ErrWatchNotFound      ErrorCode = "ERR_WATCH_NOT_FOUND"
	ErrRecoveryFailed     ErrorCode = "ERR_RECOVERY_FAILED"
	ErrInternal           ErrorCode = "ERR_INTERNAL"
)

type ErrorResp struct {
	Code      ErrorCode      `json:"code"`
	Message   string         `json:"message"`
	Retryable bool           `json:"retryable"`
	Details   map[string]any `json:"details,omitempty"`
}

func DefaultCapabilities() CapabilitySet {
	return CapabilitySet{
		Transport: []string{"tcp-json"},
		Channels:  []string{"control", "metadata", "data", "events", "recovery"},
		Features: []string{
			"auth-basic", "session-create", "resume-session", "heartbeat",
			"lookup", "getattr", "readdir", "close-dir", "create-dir", "remove-dir", "read-open",
			"create", "write", "flush", "truncate", "rename", "delete-on-close",
			"watcher-journal", "subscribe", "poll-events", "ack-events", "resync-snapshot", "unsubscribe",
			FeatureEventsWait,
			"recover-handles", "revalidate-cache", "resubscribe-watch",
			"recover-dir-cursors", FeatureBinaryData,
		},
	}
}

func NowRFC3339(now time.Time) string {
	return now.UTC().Format(time.RFC3339)
}
