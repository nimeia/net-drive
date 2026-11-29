package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"developer-mount/internal/protocol"
)

var errWorkspaceScanLimit = errors.New("workspace scan entry limit exceeded")

type workspaceEntrySignature struct {
	isDir       bool
	size        int64
	mode        fs.FileMode
	modUnixNano int64
}

type workspaceWatcherStatus struct {
	Enabled      bool   `json:"enabled"`
	Entries      int    `json:"entries"`
	LastScanAt   string `json:"last_scan_at,omitempty"`
	LastError    string `json:"last_error,omitempty"`
	ChangesFound uint64 `json:"changes_found"`
}

type workspaceWatcher struct {
	backend    *metadataBackend
	journal    *journalBroker
	interval   time.Duration
	maxEntries int

	mu           sync.RWMutex
	snapshot     map[string]workspaceEntrySignature
	lastScanAt   time.Time
	lastError    error
	changesFound uint64
	// scanFn, when set, replaces the filesystem walk. Tests use it to feed a
	// walk result that omitted a live file.
	scanFn func() (map[string]workspaceEntrySignature, error)
}

func newWorkspaceWatcher(backend *metadataBackend, journal *journalBroker, interval time.Duration, maxEntries int) *workspaceWatcher {
	if interval <= 0 {
		interval = time.Second
	}
	if maxEntries <= 0 {
		maxEntries = maxSnapshotEntries
	}
	return &workspaceWatcher{
		backend:    backend,
		journal:    journal,
		interval:   interval,
		maxEntries: maxEntries,
		snapshot:   make(map[string]workspaceEntrySignature),
	}
}

func (w *workspaceWatcher) Initialize() error {
	snapshot, err := w.scanWorkspace()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lastScanAt = time.Now()
	w.lastError = err
	if err != nil {
		return err
	}
	w.snapshot = snapshot
	return nil
}

func (w *workspaceWatcher) Run(stop <-chan struct{}) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			_ = w.ScanOnce()
		case <-stop:
			return
		}
	}
}

func (w *workspaceWatcher) ScanOnce() error {
	current, err := w.scanWorkspace()
	now := time.Now()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lastScanAt = now
	w.lastError = err
	if err != nil {
		return err
	}
	if current == nil {
		current = map[string]workspaceEntrySignature{}
	}

	for path, previous := range w.snapshot {
		next, ok := current[path]
		if !ok {
			// A walk that started before an internal rename can miss a file that
			// is already in the snapshot. Confirm it is gone before dropping the
			// node; otherwise a later open of that node returns not found.
			full := filepath.Join(w.backend.rootPath, filepath.FromSlash(path))
			if info, statErr := os.Lstat(full); statErr == nil && info.Mode()&os.ModeSymlink == 0 {
				current[path] = signatureFromFileInfo(info)
				continue
			}
			w.emitExternalChangeLocked(path, previous, protocol.EventDelete)
			continue
		}
		if next != previous {
			eventType := protocol.EventContentChanged
			if previous.isDir || next.isDir || previous.mode != next.mode {
				eventType = protocol.EventMetaChanged
			}
			w.emitExternalChangeLocked(path, next, eventType)
		}
	}
	for path, entry := range current {
		if _, ok := w.snapshot[path]; ok {
			continue
		}
		w.emitExternalChangeLocked(path, entry, protocol.EventCreate)
	}
	w.snapshot = current
	return nil
}

func (w *workspaceWatcher) MarkInternal(event protocol.WatchEvent) {
	w.mu.Lock()
	defer w.mu.Unlock()

	switch event.EventType {
	case protocol.EventDelete, protocol.EventRenameFrom:
		w.removeSnapshotPathLocked(event.Path)
	case protocol.EventRenameTo:
		w.removeSnapshotPathLocked(event.OldPath)
		w.refreshSnapshotSubtreeLocked(event.Path)
	default:
		w.refreshSnapshotPathLocked(event.Path)
	}
}

func (w *workspaceWatcher) refreshSnapshotSubtreeLocked(path string) {
	path = cleanEventPath(path)
	if path == "" {
		return
	}
	root := filepath.Join(w.backend.rootPath, filepath.FromSlash(path))
	err := filepath.WalkDir(root, func(candidate string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if candidate != root && entry.IsDir() && w.backend.profile.IsIgnoredDir(entry.Name()) {
			return filepath.SkipDir
		}
		if len(w.snapshot) >= w.maxEntries {
			return errWorkspaceScanLimit
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		relPath, err := filepath.Rel(w.backend.rootPath, candidate)
		if err != nil {
			return err
		}
		w.snapshot[filepath.ToSlash(relPath)] = signatureFromFileInfo(info)
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		w.lastError = fmt.Errorf("refresh internal path: %w", err)
	}
}

func (w *workspaceWatcher) Status() workspaceWatcherStatus {
	w.mu.RLock()
	defer w.mu.RUnlock()
	status := workspaceWatcherStatus{
		Enabled:      true,
		Entries:      len(w.snapshot),
		ChangesFound: w.changesFound,
	}
	if !w.lastScanAt.IsZero() {
		status.LastScanAt = protocol.NowRFC3339(w.lastScanAt)
	}
	if w.lastError != nil {
		status.LastError = w.lastError.Error()
	}
	return status
}

func (w *workspaceWatcher) scanWorkspace() (map[string]workspaceEntrySignature, error) {
	if w.scanFn != nil {
		return w.scanFn()
	}
	return w.walkWorkspace()
}

func (w *workspaceWatcher) walkWorkspace() (map[string]workspaceEntrySignature, error) {
	result := make(map[string]workspaceEntrySignature)
	err := filepath.WalkDir(w.backend.rootPath, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == w.backend.rootPath {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() && w.backend.profile.IsIgnoredDir(entry.Name()) {
			return filepath.SkipDir
		}
		if len(result) >= w.maxEntries {
			return errWorkspaceScanLimit
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		relPath, err := filepath.Rel(w.backend.rootPath, path)
		if err != nil {
			return err
		}
		result[filepath.ToSlash(relPath)] = signatureFromFileInfo(info)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan workspace: %w", err)
	}
	return result, nil
}

func (w *workspaceWatcher) emitExternalChangeLocked(path string, signature workspaceEntrySignature, eventType protocol.EventType) {
	nodeID, parentID := w.backend.externalPathIdentity(path)
	if eventType == protocol.EventDelete {
		w.backend.invalidateExternalPath(path, true)
	} else {
		w.backend.invalidateExternalPath(path, false)
		parentRel := filepath.ToSlash(filepath.Dir(filepath.FromSlash(path)))
		if parentRel == "." {
			parentRel = ""
		}
		if parentID == 0 {
			parentID = w.backend.ensureNode(filepath.FromSlash(parentRel), 0)
		}
		if info, err := w.backend.refreshNodeInfo(filepath.FromSlash(path), parentID); err == nil {
			nodeID = info.NodeID
			parentID = info.ParentNodeID
		}
	}
	w.journal.Append(protocol.WatchEvent{
		EventType:    eventType,
		NodeID:       nodeID,
		ParentNodeID: parentID,
		Name:         filepath.Base(filepath.FromSlash(path)),
		Path:         path,
	})
	w.changesFound++
	_ = signature
}

func (w *workspaceWatcher) refreshSnapshotPathLocked(path string) {
	path = cleanEventPath(path)
	if path == "" {
		return
	}
	info, err := os.Lstat(filepath.Join(w.backend.rootPath, filepath.FromSlash(path)))
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		w.removeSnapshotPathLocked(path)
		return
	}
	w.snapshot[path] = signatureFromFileInfo(info)
}

func (w *workspaceWatcher) removeSnapshotPathLocked(path string) {
	path = cleanEventPath(path)
	if path == "" {
		return
	}
	delete(w.snapshot, path)
	prefix := strings.TrimSuffix(path, "/") + "/"
	for candidate := range w.snapshot {
		if strings.HasPrefix(candidate, prefix) {
			delete(w.snapshot, candidate)
		}
	}
}

func signatureFromFileInfo(info fs.FileInfo) workspaceEntrySignature {
	return workspaceEntrySignature{
		isDir:       info.IsDir(),
		size:        info.Size(),
		mode:        info.Mode(),
		modUnixNano: info.ModTime().UnixNano(),
	}
}
