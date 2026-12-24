package desktop

import (
	"runtime"
	"time"

	"developer-mount/internal/buildinfo"
	"developer-mount/internal/mountcore"
	"developer-mount/internal/protocol"
	"developer-mount/internal/schedule"
)

// Both the clipboard and file export use this report. Keep an explicit
// allowlist: local status also contains hostnames, paths and process output.
type Diagnostics struct {
	SchemaVersion    int              `json:"schemaVersion"`
	Version          string           `json:"version"`
	Status           DiagnosticStatus `json:"status"`
	MountBinaryReady bool             `json:"mountBinaryReady"`
	GoVersion        string           `json:"goVersion"`
	OS               string           `json:"os"`
	Arch             string           `json:"arch"`
	CheckedAt        string           `json:"checkedAt"`
}

type DiagnosticStatus struct {
	State       string                 `json:"state"`
	StartedAt   string                 `json:"startedAt,omitempty"`
	WinFspReady bool                   `json:"winFspReady"`
	Mount       *DiagnosticMount       `json:"mount,omitempty"`
	Route       *schedule.RouteQuality `json:"route,omitempty"`
	Failure     *ConnectionFailure     `json:"failure,omitempty"`
}

type DiagnosticMount struct {
	Scheduled         bool                   `json:"scheduled"`
	TLS               bool                   `json:"tls"`
	TLSInsecure       bool                   `json:"tlsInsecure"`
	ReadOnly          bool                   `json:"readOnly"`
	NetworkVolume     bool                   `json:"networkVolume"`
	WritebackPending  int                    `json:"writebackPending,omitempty"`
	WritebackFailed   int                    `json:"writebackFailed,omitempty"`
	WritebackConflict int                    `json:"writebackConflict,omitempty"`
	ProtocolRTTMS     int64                  `json:"protocolRttMs,omitempty"`
	Watch             *mountcore.WatchHealth `json:"watch,omitempty"`
	Git               *protocol.GitHint      `json:"git,omitempty"`
}

func (m *Manager) Diagnostics() Diagnostics {
	s := m.Status()
	m.mu.Lock()
	writebackDir := m.writebackDir
	rtt := m.protocolRTTMS
	m.mu.Unlock()
	status := DiagnosticStatus{State: s.State, WinFspReady: s.WinFspReady, Route: s.Route, Failure: s.Failure}
	// A failed wizard check may refer to a different workspace from the
	// last mount. Report configuration flags only for a running mount.
	if s.State == "mounted" || s.State == "connecting" || s.State == "unmounting" {
		status.StartedAt = s.StartedAt
		pending, failed, conflict := writebackCounts(s.Writeback)
		health := mountcore.ReadWatchHealth(mountcore.WatchHealthPath(writebackDir))
		var watch *mountcore.WatchHealth
		if health.LastEventAt != "" || health.OverflowCount > 0 || health.Degraded {
			copied := health
			watch = &copied
		}
		status.Mount = &DiagnosticMount{
			Scheduled: usesSchedule(s.Workspace), TLS: s.Workspace.TLS,
			TLSInsecure:       s.Workspace.TLS && s.Workspace.TLSInsecure,
			ReadOnly:          s.Workspace.ReadOnly,
			NetworkVolume:     s.Workspace.NetworkVolume,
			WritebackPending:  pending,
			WritebackFailed:   failed,
			WritebackConflict: conflict,
			ProtocolRTTMS:     rtt,
			Watch:             watch,
			Git:               m.RemoteGit(),
		}
	}
	return Diagnostics{
		SchemaVersion:    2,
		Version:          buildinfo.Version,
		Status:           status,
		MountBinaryReady: m.mountBinaryPath() != "",
		GoVersion:        runtime.Version(),
		OS:               runtime.GOOS,
		Arch:             runtime.GOARCH,
		CheckedAt:        time.Now().Format(time.RFC3339),
	}
}

func writebackCounts(entries []mountcore.WritebackSnapshot) (pending, failed, conflict int) {
	for _, entry := range entries {
		switch entry.State {
		case mountcore.WritebackPending, mountcore.WritebackUploading, mountcore.WritebackDirty:
			pending++
		case mountcore.WritebackFailed:
			failed++
		case mountcore.WritebackConflict:
			conflict++
		}
	}
	return
}
