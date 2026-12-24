package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"developer-mount/internal/buildinfo"
	"developer-mount/internal/protocol"
)

var ServerVersion = buildinfo.Version

type RuntimeStatus struct {
	Running             bool   `json:"running"`
	ActiveConnections   int64  `json:"active_connections"`
	TotalRequests       uint64 `json:"total_requests"`
	ErrorResponses      uint64 `json:"error_responses"`
	RejectedConnections uint64 `json:"rejected_connections"`
	Sessions            int    `json:"sessions"`
	ActiveSessions      int    `json:"active_sessions"`
	Nodes               int    `json:"nodes"`
	OpenHandles         int    `json:"open_handles"`
	OpenDirCursors      int    `json:"open_dir_cursors"`
	JournalEvents       int    `json:"journal_events"`
	Watches             int    `json:"watches"`
}

type ServerStatus struct {
	Name             string                     `json:"name"`
	Version          string                     `json:"version"`
	Addr             string                     `json:"addr"`
	RootPath         string                     `json:"root_path"`
	JournalRetention int                        `json:"journal_retention"`
	StartedAt        string                     `json:"started_at"`
	UptimeSeconds    int64                      `json:"uptime_seconds"`
	Capabilities     []string                   `json:"capabilities"`
	Runtime          RuntimeStatus              `json:"runtime"`
	Cache            MetadataCacheStats         `json:"cache"`
	WorkspaceWatcher *workspaceWatcherStatus    `json:"workspace_watcher,omitempty"`
	Mounts           []MountRecord              `json:"mounts,omitempty"`
	WorkspaceProfile *protocol.WorkspaceProfile `json:"workspace_profile,omitempty"`
	Git              *protocol.GitHint          `json:"git,omitempty"`
}

type HealthStatus struct {
	OK      bool              `json:"ok"`
	Status  string            `json:"status"`
	Checks  map[string]string `json:"checks"`
	Version string            `json:"version"`
}

var DefaultStatusCapabilities = []string{
	"control", "metadata", "data", "events", "recovery",
	"writable-mount", "directory-mutation", "workspace-profile",
	"small-file-cache", "journal-polling", "external-workspace-watch",
	"events-wait", "token-acl", "token-exchange",
	"tls", "audit-jsonl",
	"runtime-snapshot", "lock-wait-observer", "control-op-latency", "fault-log-observer",
}

func (s *Server) SnapshotStatus(now time.Time) ServerStatus {
	root := s.RootPath
	status := ServerStatus{
		Name:             "devmount-server",
		Version:          ServerVersion,
		Addr:             s.Addr,
		RootPath:         root,
		JournalRetention: s.JournalRetention,
		StartedAt:        s.StartedAt.UTC().Format(time.RFC3339),
		UptimeSeconds:    max(0, int64(now.Sub(s.StartedAt).Seconds())),
		Capabilities:     append([]string(nil), DefaultStatusCapabilities...),
		Runtime: RuntimeStatus{
			Running:             s.running.Load(),
			ActiveConnections:   s.activeConns.Load(),
			TotalRequests:       s.totalRequests.Load(),
			ErrorResponses:      s.errorResponses.Load(),
			RejectedConnections: s.rejectedConns.Load(),
		},
	}
	if s.SessionManager != nil {
		sessions := s.SessionManager.RuntimeSnapshot(now)
		status.Runtime.Sessions, status.Runtime.ActiveSessions = sessions.Total, sessions.Active
	}
	if s.Backend != nil {
		status.RootPath = s.Backend.rootPath
		status.Cache = s.Backend.Stats()
		status.Runtime.Nodes, status.Runtime.OpenHandles, status.Runtime.OpenDirCursors = s.Backend.ObjectCounts()
	}
	if s.Journal != nil {
		status.Runtime.JournalEvents, status.Runtime.Watches = s.Journal.Counts()
	}
	if s.workspaceWatcher != nil {
		watcherStatus := s.workspaceWatcher.Status()
		status.WorkspaceWatcher = &watcherStatus
	}
	status.Mounts = s.SnapshotMounts()
	if s.Backend != nil {
		info := s.Backend.ProfileInfo()
		status.WorkspaceProfile = &info
		status.Git = snapshotGit(s.Backend.rootPath)
	}
	return status
}

func snapshotGit(root string) *protocol.GitHint {
	if root == "" {
		return nil
	}
	headPath := filepath.Join(root, ".git", "HEAD")
	data, err := os.ReadFile(headPath)
	if err != nil {
		return nil
	}
	hint := &protocol.GitHint{Present: true}
	line := strings.TrimSpace(string(data))
	if ref, ok := strings.CutPrefix(line, "ref: "); ok {
		ref = strings.TrimSpace(ref)
		if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			hint.Branch = branch
		}
		if sha, err := os.ReadFile(filepath.Join(root, ".git", filepath.FromSlash(ref))); err == nil {
			hint.Head = strings.TrimSpace(string(sha))
			if len(hint.Head) > 40 {
				hint.Head = hint.Head[:40]
			}
		}
		return hint
	}
	if len(line) > 40 {
		line = line[:40]
	}
	hint.Head = line
	return hint
}

func (s *Server) SnapshotHealth() (HealthStatus, int) {
	health := HealthStatus{OK: true, Status: "ready", Version: ServerVersion, Checks: make(map[string]string)}
	if !s.running.Load() {
		health.OK = false
		health.Status = "not_ready"
		health.Checks["server"] = "not running"
	} else {
		health.Checks["server"] = "ok"
	}
	if s.Backend == nil {
		health.OK = false
		health.Status = "not_ready"
		health.Checks["workspace"] = "backend not initialized"
	} else if info, err := os.Stat(s.Backend.rootPath); err != nil || !info.IsDir() {
		health.OK = false
		health.Status = "degraded"
		health.Checks["workspace"] = "unavailable"
	} else {
		health.Checks["workspace"] = "ok"
	}
	if s.workspaceWatcher != nil {
		watcher := s.workspaceWatcher.Status()
		if watcher.LastError != "" {
			health.OK = false
			health.Status = "degraded"
			health.Checks["workspace_watcher"] = watcher.LastError
		} else {
			health.Checks["workspace_watcher"] = "ok"
		}
	} else if s.DisableWatch {
		health.Checks["workspace_watcher"] = "disabled"
	}
	if !health.OK {
		return health, http.StatusServiceUnavailable
	}
	return health, http.StatusOK
}

func NewStatusHandler(s *Server) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		health, statusCode := s.SnapshotHealth()
		writeStatusJSON(w, statusCode, health)
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeStatusJSON(w, http.StatusOK, s.SnapshotStatus(time.Now()))
	})
	mux.HandleFunc("/runtimez", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeStatusJSON(w, http.StatusOK, s.SnapshotRuntime(time.Now()))
	})
	return mux
}

func writeStatusJSON(w http.ResponseWriter, statusCode int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(value)
}
