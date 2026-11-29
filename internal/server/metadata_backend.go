package server

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"developer-mount/internal/protocol"
)

const defaultMetadataCacheTTL = 2 * time.Second
const maxSnapshotEntries = 50000

var (
	errInvalidHandle     = errors.New("invalid handle")
	errAlreadyExists     = errors.New("already exists")
	errNotDir            = errors.New("not a directory")
	errIsDir             = errors.New("is a directory")
	errDirectoryNotEmpty = errors.New("directory not empty")
	errAccessDenied      = errors.New("access denied")
)

type nodeRecord struct {
	id       uint64
	parentID uint64
	relPath  string
}

type dirCursor struct {
	id             uint64
	ownerSessionID uint64
	nodeID         uint64
	entries        []protocol.DirEntry
}

type fileHandle struct {
	mu             sync.RWMutex
	id             uint64
	ownerSessionID uint64
	nodeID         uint64
	parentID       uint64
	relPath        string
	file           *os.File
	size           int64
	writable       bool
	metadataFresh  bool
	deleteOnClose  bool
	pathDetached   bool
	closed         bool
}

type recoveredHandleKey struct {
	sessionID        uint64
	previousHandleID uint64
}

type recoveredCursorKey struct {
	sessionID           uint64
	previousDirCursorID uint64
}

type metadataBackend struct {
	rootPath     string
	resolvedRoot string
	now          func() time.Time
	cacheTTL     time.Duration

	nextNodeID      atomic.Uint64
	nextCursorID    atomic.Uint64
	nextHandleID    atomic.Uint64
	cacheGeneration atomic.Uint64
	recoveryMu      sync.Mutex

	stats   metadataCacheStats
	profile workspaceProfile
	diag    metadataDiagnostics

	mu               observedRWMutex
	nodesByID        map[uint64]nodeRecord
	nodesByPath      map[string]uint64
	cursors          map[uint64]dirCursor
	handles          map[uint64]*fileHandle
	attrCache        map[string]attrCacheEntry
	negativeCache    map[string]negativeCacheEntry
	dirSnapshots     map[uint64]dirSnapshotEntry
	smallFileCache   map[string]smallFileCacheEntry
	recoveredHandles map[recoveredHandleKey]uint64
	recoveredCursors map[recoveredCursorKey]uint64
}

func newMetadataBackend(rootPath string) (*metadataBackend, error) {
	absRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, fmt.Errorf("abs root path: %w", err)
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("stat root path: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("root path must be a directory")
	}
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve root path: %w", err)
	}
	b := &metadataBackend{
		rootPath:         absRoot,
		resolvedRoot:     resolvedRoot,
		now:              time.Now,
		cacheTTL:         defaultMetadataCacheTTL,
		profile:          inferWorkspaceProfile(absRoot),
		nodesByID:        make(map[uint64]nodeRecord),
		nodesByPath:      make(map[string]uint64),
		cursors:          make(map[uint64]dirCursor),
		handles:          make(map[uint64]*fileHandle),
		attrCache:        make(map[string]attrCacheEntry),
		negativeCache:    make(map[string]negativeCacheEntry),
		dirSnapshots:     make(map[uint64]dirSnapshotEntry),
		smallFileCache:   make(map[string]smallFileCacheEntry),
		recoveredHandles: make(map[recoveredHandleKey]uint64),
		recoveredCursors: make(map[recoveredCursorKey]uint64),
	}
	b.nextNodeID.Store(1)
	b.nextCursorID.Store(1000)
	b.nextHandleID.Store(2000)
	b.nodesByID[1] = nodeRecord{id: 1, parentID: 1, relPath: ""}
	b.nodesByPath[""] = 1
	if _, err := b.refreshNodeInfo("", 1); err != nil {
		return nil, err
	}
	_ = b.prefetchRoot()
	return b, nil
}

func (b *metadataBackend) RootNodeID() uint64 { return 1 }

func (b *metadataBackend) Stats() MetadataCacheStats { return b.stats.snapshot() }

func (b *metadataBackend) Profile() workspaceProfile { return b.profile }

func (b *metadataBackend) ObjectCounts() (nodes, handles, cursors int) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.nodesByID), len(b.handles), len(b.cursors)
}

func (b *metadataBackend) Lookup(parentNodeID uint64, name string) (protocol.NodeInfo, error) {
	if !isValidSingleName(name) {
		return protocol.NodeInfo{}, os.ErrNotExist
	}
	parent, err := b.nodeByID(parentNodeID)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	childRel := strings.TrimPrefix(filepath.Join(parent.relPath, name), string(filepath.Separator))
	if b.isNegativeCached(childRel) {
		return b.nodeInfoForPath(childRel, parentNodeID)
	}
	info, err := b.nodeInfoForPath(childRel, parentNodeID)
	if err == nil || !os.IsNotExist(err) {
		return info, err
	}
	actualName, resolveErr := b.caseInsensitiveChildName(parent.relPath, name)
	if resolveErr != nil {
		return protocol.NodeInfo{}, resolveErr
	}
	childRel = strings.TrimPrefix(filepath.Join(parent.relPath, actualName), string(filepath.Separator))
	b.clearNegative(strings.TrimPrefix(filepath.Join(parent.relPath, name), string(filepath.Separator)))
	return b.nodeInfoForPath(childRel, parentNodeID)
}

func (b *metadataBackend) caseInsensitiveChildName(parentRel, requested string) (string, error) {
	parentAbs, err := b.secureAbsPath(parentRel, false)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(parentAbs)
	if err != nil {
		return "", err
	}
	match := ""
	for _, entry := range entries {
		if !strings.EqualFold(entry.Name(), requested) {
			continue
		}
		if match != "" && match != entry.Name() {
			return "", errAccessDenied
		}
		match = entry.Name()
	}
	if match == "" {
		return "", os.ErrNotExist
	}
	return match, nil
}

func (b *metadataBackend) GetAttr(nodeID uint64) (protocol.NodeInfo, error) {
	rec, err := b.nodeByID(nodeID)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	return b.nodeInfoForPath(rec.relPath, rec.parentID)
}

func (b *metadataBackend) OpenDir(nodeID uint64) (uint64, error) {
	return b.OpenDirForSession(0, nodeID)
}

func (b *metadataBackend) OpenDirForSession(sessionID, nodeID uint64) (uint64, error) {
	entries, err := b.snapshotDir(nodeID)
	if err != nil {
		return 0, err
	}
	cursorID := b.nextCursorID.Add(1)
	b.mu.Lock()
	b.cursors[cursorID] = dirCursor{id: cursorID, ownerSessionID: sessionID, nodeID: nodeID, entries: entries}
	b.mu.Unlock()
	return cursorID, nil
}

func (b *metadataBackend) ReadDir(cursorID uint64, cookie uint64, maxEntries uint32) (protocol.ReadDirResp, error) {
	return b.ReadDirForSession(0, cursorID, cookie, maxEntries)
}

func (b *metadataBackend) ReadDirForSession(sessionID, cursorID uint64, cookie uint64, maxEntries uint32) (protocol.ReadDirResp, error) {
	b.mu.RLock()
	cursor, ok := b.cursors[cursorID]
	b.mu.RUnlock()
	if !ok {
		return protocol.ReadDirResp{}, os.ErrNotExist
	}
	if cursor.ownerSessionID != sessionID {
		return protocol.ReadDirResp{}, errAccessDenied
	}
	start := int(cookie)
	if start < 0 || start > len(cursor.entries) {
		start = len(cursor.entries)
	}
	if maxEntries == 0 {
		maxEntries = 128
	}
	end := start + int(maxEntries)
	if end > len(cursor.entries) {
		end = len(cursor.entries)
	}
	return protocol.ReadDirResp{
		Entries:    append([]protocol.DirEntry(nil), cursor.entries[start:end]...),
		NextCookie: uint64(end),
		EOF:        end >= len(cursor.entries),
	}, nil
}

func (b *metadataBackend) CloseDir(cursorID uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.cursors[cursorID]; !ok {
		return os.ErrNotExist
	}
	delete(b.cursors, cursorID)
	return nil
}

func (b *metadataBackend) pruneExpiredCachesLocked(now time.Time) {
	started := time.Now()
	defer func() { b.diag.cachePrune.observe(time.Since(started)) }()
	for relPath, entry := range b.attrCache {
		if now.After(entry.expiresAt) {
			delete(b.attrCache, relPath)
		}
	}
	for relPath, entry := range b.negativeCache {
		if now.After(entry.expiresAt) {
			delete(b.negativeCache, relPath)
		}
	}
	for nodeID, snapshot := range b.dirSnapshots {
		if now.After(snapshot.expiresAt) {
			delete(b.dirSnapshots, nodeID)
		}
	}
	for relPath, entry := range b.smallFileCache {
		if now.After(entry.expiresAt) {
			delete(b.smallFileCache, relPath)
		}
	}
}

func (b *metadataBackend) CloseDirForSession(sessionID, cursorID uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	cursor, ok := b.cursors[cursorID]
	if !ok {
		return errInvalidHandle
	}
	if cursor.ownerSessionID != sessionID {
		return errAccessDenied
	}
	delete(b.cursors, cursorID)
	for key, recoveredCursorID := range b.recoveredCursors {
		if recoveredCursorID == cursorID {
			delete(b.recoveredCursors, key)
		}
	}
	return nil
}

func (b *metadataBackend) RecoverDirCursorForSession(sessionID, previousDirCursorID, nodeID uint64) (uint64, error) {
	b.recoveryMu.Lock()
	defer b.recoveryMu.Unlock()

	key := recoveredCursorKey{sessionID: sessionID, previousDirCursorID: previousDirCursorID}
	if previousDirCursorID != 0 {
		b.mu.RLock()
		recoveredCursorID, recovered := b.recoveredCursors[key]
		recoveredCursor, ok := b.cursors[recoveredCursorID]
		b.mu.RUnlock()
		if recovered && ok && recoveredCursor.ownerSessionID == sessionID {
			return recoveredCursorID, nil
		}
		if err := b.CloseDirForSession(sessionID, previousDirCursorID); err != nil &&
			!errors.Is(err, errInvalidHandle) && !errors.Is(err, errAccessDenied) {
			return 0, err
		}
	}
	cursorID, err := b.OpenDirForSession(sessionID, nodeID)
	if err != nil {
		return 0, err
	}
	if previousDirCursorID != 0 {
		b.mu.Lock()
		b.recoveredCursors[key] = cursorID
		b.mu.Unlock()
	}
	return cursorID, nil
}

func (b *metadataBackend) CreateDirectory(parentNodeID uint64, name string) (protocol.NodeInfo, error) {
	if !isValidSingleName(name) {
		return protocol.NodeInfo{}, os.ErrNotExist
	}
	parent, err := b.nodeByID(parentNodeID)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	parentInfo, err := b.nodeInfoForPath(parent.relPath, parent.parentID)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	if parentInfo.FileType != protocol.FileTypeDirectory {
		return protocol.NodeInfo{}, errNotDir
	}
	if _, err := b.caseInsensitiveChildName(parent.relPath, name); err == nil {
		return protocol.NodeInfo{}, errAlreadyExists
	} else if !os.IsNotExist(err) {
		return protocol.NodeInfo{}, err
	}
	relPath := strings.TrimPrefix(filepath.Join(parent.relPath, name), string(filepath.Separator))
	abs, err := b.secureAbsPath(relPath, true)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	b.cacheGeneration.Add(1)
	if err := os.Mkdir(abs, 0o755); err != nil {
		if os.IsExist(err) {
			return protocol.NodeInfo{}, errAlreadyExists
		}
		if os.IsPermission(err) {
			return protocol.NodeInfo{}, errAccessDenied
		}
		return protocol.NodeInfo{}, err
	}
	b.invalidateEntry(relPath)
	nodeID := b.ensureNode(relPath, parentNodeID)
	entry, err := b.refreshNodeInfo(relPath, parentNodeID)
	if err != nil {
		_ = os.Remove(abs)
		b.removePathMapping(relPath)
		b.invalidateDirSnapshot(parentNodeID)
		return protocol.NodeInfo{}, err
	}
	if entry.NodeID != nodeID {
		return protocol.NodeInfo{}, fmt.Errorf("directory node identity changed")
	}
	b.upsertCachedDirSnapshot(parentNodeID, entry)
	return entry, nil
}

func (b *metadataBackend) RemoveDirectory(parentNodeID uint64, name string) error {
	if !isValidSingleName(name) {
		return os.ErrNotExist
	}
	parent, err := b.nodeByID(parentNodeID)
	if err != nil {
		return err
	}
	actualName, err := b.caseInsensitiveChildName(parent.relPath, name)
	if err != nil {
		return err
	}
	name = actualName
	relPath := strings.TrimPrefix(filepath.Join(parent.relPath, name), string(filepath.Separator))
	abs, err := b.secureAbsPath(relPath, false)
	if err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errNotDir
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		if os.IsPermission(err) {
			return errAccessDenied
		}
		return err
	}
	if len(entries) != 0 {
		return errDirectoryNotEmpty
	}
	b.cacheGeneration.Add(1)
	if err := os.Remove(abs); err != nil {
		if os.IsPermission(err) {
			return errAccessDenied
		}
		return err
	}
	b.removePathMapping(relPath)
	b.invalidateEntry(relPath)
	b.removeCachedDirSnapshotEntry(parentNodeID, name)
	b.recordNegative(relPath)
	return nil
}

func (b *metadataBackend) OpenFile(nodeID uint64, writable, truncate bool) (uint64, int64, error) {
	return b.OpenFileForSession(0, nodeID, writable, truncate)
}

func (b *metadataBackend) OpenFileForSession(sessionID, nodeID uint64, writable, truncate bool) (uint64, int64, error) {
	rec, err := b.nodeByID(nodeID)
	if err != nil {
		return 0, 0, err
	}
	abs, err := b.secureAbsPath(rec.relPath, false)
	if err != nil {
		return 0, 0, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return 0, 0, err
	}
	if info.IsDir() {
		return 0, 0, errIsDir
	}
	flags := os.O_RDONLY
	if writable {
		flags = os.O_RDWR
		if truncate {
			flags |= os.O_TRUNC
		}
	}
	f, err := openFileShared(abs, flags, 0)
	if err != nil {
		if os.IsPermission(err) {
			return 0, 0, errAccessDenied
		}
		return 0, 0, err
	}
	currentSize := info.Size()
	if truncate {
		currentSize = 0
	}
	handleID := b.nextHandleID.Add(1)
	b.mu.Lock()
	b.handles[handleID] = &fileHandle{id: handleID, ownerSessionID: sessionID, nodeID: nodeID, parentID: rec.parentID, relPath: rec.relPath, file: f, size: currentSize, writable: writable}
	b.mu.Unlock()
	if writable || truncate {
		b.cacheGeneration.Add(1)
		b.invalidateEntry(rec.relPath)
		if truncate {
			b.refreshNodeInfoAndPatchParent(rec.relPath, rec.parentID)
		}
	}
	return handleID, currentSize, nil
}

func (b *metadataBackend) CreateFile(parentNodeID uint64, name string, overwrite bool) (protocol.NodeInfo, uint64, error) {
	return b.CreateFileForSession(0, parentNodeID, name, overwrite)
}

func (b *metadataBackend) CreateFileForSession(sessionID, parentNodeID uint64, name string, overwrite bool) (protocol.NodeInfo, uint64, error) {
	if !isValidSingleName(name) {
		return protocol.NodeInfo{}, 0, os.ErrNotExist
	}
	parent, err := b.nodeByID(parentNodeID)
	if err != nil {
		return protocol.NodeInfo{}, 0, err
	}
	parentInfo, err := b.nodeInfoForPath(parent.relPath, parent.parentID)
	if err != nil {
		return protocol.NodeInfo{}, 0, err
	}
	if parentInfo.FileType != protocol.FileTypeDirectory {
		return protocol.NodeInfo{}, 0, errNotDir
	}
	if createNeedsCaseProbe(overwrite) {
		if actualName, lookupErr := b.caseInsensitiveChildName(parent.relPath, name); lookupErr == nil {
			if !overwrite {
				return protocol.NodeInfo{}, 0, errAlreadyExists
			}
			name = actualName
		} else if !os.IsNotExist(lookupErr) {
			return protocol.NodeInfo{}, 0, lookupErr
		}
	}
	relPath := strings.TrimPrefix(filepath.Join(parent.relPath, name), string(filepath.Separator))
	abs, err := b.secureAbsPath(relPath, true)
	if err != nil {
		return protocol.NodeInfo{}, 0, err
	}
	flags := os.O_CREATE | os.O_RDWR
	if overwrite {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_EXCL
	}
	if existing, statErr := os.Stat(abs); statErr == nil && existing.IsDir() {
		return protocol.NodeInfo{}, 0, errIsDir
	}
	f, err := openFileShared(abs, flags, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return protocol.NodeInfo{}, 0, errAlreadyExists
		}
		if os.IsPermission(err) {
			return protocol.NodeInfo{}, 0, errAccessDenied
		}
		return protocol.NodeInfo{}, 0, err
	}
	nodeID := b.ensureNode(relPath, parentNodeID)
	handleID := b.nextHandleID.Add(1)
	b.cacheGeneration.Add(1)
	b.mu.Lock()
	b.handles[handleID] = &fileHandle{id: handleID, ownerSessionID: sessionID, nodeID: nodeID, parentID: parentNodeID, relPath: relPath, file: f, size: 0, writable: true}
	b.mu.Unlock()
	b.invalidateEntry(relPath)
	entry, err := b.refreshNodeInfo(relPath, parentNodeID)
	if err != nil {
		_ = f.Close()
		b.invalidateDirSnapshot(parentNodeID)
		return protocol.NodeInfo{}, 0, err
	}
	b.upsertCachedDirSnapshot(parentNodeID, entry)
	return entry, handleID, nil
}

func (b *metadataBackend) ReadFile(handleID uint64, offset int64, length uint32) ([]byte, bool, error) {
	return b.ReadFileForSession(0, handleID, offset, length)
}

func (b *metadataBackend) ReadFileForSession(sessionID, handleID uint64, offset int64, length uint32) ([]byte, bool, error) {
	h, err := b.handleForSession(sessionID, handleID)
	if err != nil {
		return nil, false, err
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed {
		return nil, false, errInvalidHandle
	}
	if offset < 0 {
		return nil, false, fmt.Errorf("invalid offset")
	}
	if !h.writable {
		if data, ok := b.cachedSmallFileData(h.relPath); ok {
			b.stats.smallFileHits.Add(1)
			if offset > int64(len(data)) {
				return []byte{}, true, nil
			}
			end := int(offset) + int(length)
			if length == 0 || end > len(data) {
				end = len(data)
			}
			slice := append([]byte(nil), data[offset:int64(end)]...)
			eof := int64(end) >= int64(len(data))
			return slice, eof, nil
		}
		b.stats.smallFileMisses.Add(1)
		if data, ok, err := b.loadSmallFileCache(h.relPath); err == nil && ok {
			if offset > int64(len(data)) {
				return []byte{}, true, nil
			}
			end := int(offset) + int(length)
			if length == 0 || end > len(data) {
				end = len(data)
			}
			slice := append([]byte(nil), data[offset:int64(end)]...)
			eof := int64(end) >= int64(len(data))
			return slice, eof, nil
		}
	}
	if length == 0 {
		length = 4096
	}
	buf := make([]byte, length)
	n, err := h.file.ReadAt(buf, offset)
	if err != nil && err != io.EOF {
		return nil, false, err
	}
	buf = buf[:n]
	eof := offset+int64(n) >= h.size || err == io.EOF
	return buf, eof, nil
}

func (b *metadataBackend) WriteFile(handleID uint64, offset int64, data []byte) (int, int64, error) {
	return b.WriteFileForSession(0, handleID, offset, data)
}

func (b *metadataBackend) WriteFileForSession(sessionID, handleID uint64, offset int64, data []byte) (int, int64, error) {
	h, err := b.handleForSession(sessionID, handleID)
	if err != nil {
		return 0, 0, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 0, 0, errInvalidHandle
	}
	if !h.writable {
		return 0, 0, errAccessDenied
	}
	if offset < 0 {
		return 0, 0, fmt.Errorf("invalid offset")
	}
	started := time.Now()
	n, err := h.file.WriteAt(data, offset)
	b.diag.writeSyscall.observe(time.Since(started))
	if err != nil {
		return n, h.size, err
	}
	started = time.Now()
	if end := offset + int64(n); end > h.size {
		h.size = end
	}
	newSize := h.size
	h.metadataFresh = false
	b.invalidateEntry(h.relPath)
	b.diag.writeFinalize.observe(time.Since(started))
	return n, newSize, nil
}

func (b *metadataBackend) FlushHandle(handleID uint64) error {
	return b.FlushHandleForSession(0, handleID)
}

func (b *metadataBackend) FlushHandleForSession(sessionID, handleID uint64) error {
	h, err := b.handleForSession(sessionID, handleID)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return errInvalidHandle
	}
	if !h.writable {
		// Windows Sync on a read-only handle returns "Access is denied", and
		// the request path reports that as ERR_INTERNAL. This handle did not
		// write the file, so there is nothing to make durable.
		return nil
	}
	started := time.Now()
	if err := h.file.Sync(); err != nil {
		b.diag.flushSync.observe(time.Since(started))
		return err
	}
	b.diag.flushSync.observe(time.Since(started))
	started = time.Now()
	if err := b.publishHandleMetadata(h); err != nil {
		b.diag.flushFinalize.observe(time.Since(started))
		return err
	}
	h.metadataFresh = true
	b.diag.flushFinalize.observe(time.Since(started))
	return nil
}

func (b *metadataBackend) publishHandleMetadata(h *fileHandle) error {
	info, err := h.file.Stat()
	if err != nil {
		b.invalidateDirSnapshot(h.parentID)
		return err
	}
	fileType := protocol.FileTypeFile
	if info.IsDir() {
		fileType = protocol.FileTypeDirectory
	}
	entry := protocol.NodeInfo{
		NodeID:       h.nodeID,
		ParentNodeID: h.parentID,
		Name:         info.Name(),
		FileType:     fileType,
		Size:         info.Size(),
		Mode:         uint32(info.Mode()),
		ModTime:      protocol.NowRFC3339(info.ModTime()),
	}
	b.mu.Lock()
	delete(b.negativeCache, h.relPath)
	b.attrCache[h.relPath] = attrCacheEntry{info: entry, expiresAt: b.now().Add(b.cacheTTL)}
	b.mu.Unlock()
	b.upsertCachedDirSnapshot(h.parentID, entry)
	return nil
}

func (b *metadataBackend) TruncateHandle(handleID uint64, size int64) (int64, error) {
	return b.TruncateHandleForSession(0, handleID, size)
}

func (b *metadataBackend) TruncateHandleForSession(sessionID, handleID uint64, size int64) (int64, error) {
	if size < 0 {
		return 0, fmt.Errorf("invalid size")
	}
	h, err := b.handleForSession(sessionID, handleID)
	if err != nil {
		return 0, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 0, errInvalidHandle
	}
	if !h.writable {
		return 0, errAccessDenied
	}
	if err := h.file.Truncate(size); err != nil {
		return 0, err
	}
	h.size = size
	h.metadataFresh = true
	b.invalidateEntry(h.relPath)
	b.refreshNodeInfoAndPatchParent(h.relPath, h.parentID)
	return size, nil
}

func (b *metadataBackend) SetDeleteOnClose(handleID uint64, enabled bool) error {
	return b.SetDeleteOnCloseForSession(0, handleID, enabled)
}

func (b *metadataBackend) SetDeleteOnCloseForSession(sessionID, handleID uint64, enabled bool) error {
	h, err := b.handleForSession(sessionID, handleID)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return errInvalidHandle
	}
	h.deleteOnClose = enabled
	return nil
}

func (b *metadataBackend) CloseHandle(handleID uint64) error {
	return b.CloseHandleForSession(0, handleID)
}

func (b *metadataBackend) CloseHandleForSession(sessionID, handleID uint64) error {
	b.mu.Lock()
	h, ok := b.handles[handleID]
	if !ok {
		b.mu.Unlock()
		return errInvalidHandle
	}
	if h.ownerSessionID != sessionID {
		b.mu.Unlock()
		return errAccessDenied
	}
	delete(b.handles, handleID)
	for key, recoveredHandleID := range b.recoveredHandles {
		if recoveredHandleID == handleID {
			delete(b.recoveredHandles, key)
		}
	}
	b.mu.Unlock()

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return errInvalidHandle
	}
	closeErr := h.file.Close()
	if closeErr != nil {
		return closeErr
	}
	h.closed = true
	if h.deleteOnClose {
		if h.pathDetached {
			return nil
		}
		abs, err := b.secureAbsPath(h.relPath, false)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil {
			err = os.Remove(abs)
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		b.removePathMapping(h.relPath)
		b.invalidateEntry(h.relPath)
		b.removeCachedDirSnapshotEntry(h.parentID, filepath.Base(h.relPath))
		b.recordNegative(h.relPath)
		return nil
	}
	if h.writable && !h.metadataFresh {
		b.invalidateEntry(h.relPath)
		b.refreshNodeInfoAndPatchParent(h.relPath, h.parentID)
	}
	return nil
}

func (b *metadataBackend) CloseSession(sessionID uint64) {
	var handleIDs []uint64
	b.mu.RLock()
	for id, h := range b.handles {
		if h.ownerSessionID == sessionID {
			handleIDs = append(handleIDs, id)
		}
	}
	b.mu.RUnlock()
	for _, handleID := range handleIDs {
		_ = b.CloseHandleForSession(sessionID, handleID)
	}

	b.mu.Lock()
	for id, cursor := range b.cursors {
		if cursor.ownerSessionID == sessionID {
			delete(b.cursors, id)
		}
	}
	for key := range b.recoveredHandles {
		if key.sessionID == sessionID {
			delete(b.recoveredHandles, key)
		}
	}
	for key := range b.recoveredCursors {
		if key.sessionID == sessionID {
			delete(b.recoveredCursors, key)
		}
	}
	b.mu.Unlock()
}

func (b *metadataBackend) CloseAll() {
	type ownedHandle struct {
		id        uint64
		sessionID uint64
	}
	var handles []ownedHandle
	b.mu.RLock()
	for id, h := range b.handles {
		handles = append(handles, ownedHandle{id: id, sessionID: h.ownerSessionID})
	}
	b.mu.RUnlock()
	for _, handle := range handles {
		_ = b.CloseHandleForSession(handle.sessionID, handle.id)
	}

	b.mu.Lock()
	clear(b.cursors)
	clear(b.recoveredHandles)
	clear(b.recoveredCursors)
	b.mu.Unlock()
}

func (b *metadataBackend) RenamePath(srcParentNodeID uint64, srcName string, dstParentNodeID uint64, dstName string, replace bool) (protocol.NodeInfo, error) {
	if !isValidSingleName(srcName) || !isValidSingleName(dstName) {
		return protocol.NodeInfo{}, os.ErrNotExist
	}
	srcParent, err := b.nodeByID(srcParentNodeID)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	dstParent, err := b.nodeByID(dstParentNodeID)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	actualSrcName, err := b.caseInsensitiveChildName(srcParent.relPath, srcName)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	srcName = actualSrcName
	actualDstName, dstLookupErr := b.caseInsensitiveChildName(dstParent.relPath, dstName)
	sameEntry := dstLookupErr == nil && srcParentNodeID == dstParentNodeID && actualDstName == actualSrcName
	if dstLookupErr == nil && !sameEntry {
		if !replace {
			return protocol.NodeInfo{}, errAlreadyExists
		}
		dstName = actualDstName
	} else if dstLookupErr != nil && !os.IsNotExist(dstLookupErr) {
		return protocol.NodeInfo{}, dstLookupErr
	}
	srcRel := strings.TrimPrefix(filepath.Join(srcParent.relPath, srcName), string(filepath.Separator))
	dstRel := strings.TrimPrefix(filepath.Join(dstParent.relPath, dstName), string(filepath.Separator))
	srcAbs, err := b.secureAbsPath(srcRel, false)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	dstAbs, err := b.secureAbsPath(dstRel, true)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	if sameEntry && srcRel != dstRel {
		dstParentAbs, parentErr := b.secureAbsPath(dstParent.relPath, false)
		if parentErr != nil {
			return protocol.NodeInfo{}, parentErr
		}
		dstAbs = filepath.Join(dstParentAbs, dstName)
	}
	started := time.Now()
	if _, err := os.Stat(srcAbs); err != nil {
		b.diag.renamePrecheck.observe(time.Since(started))
		return protocol.NodeInfo{}, err
	}
	if _, err := os.Stat(dstAbs); err == nil && !replace && !sameEntry {
		b.diag.renamePrecheck.observe(time.Since(started))
		return protocol.NodeInfo{}, errAlreadyExists
	} else if err != nil && !os.IsNotExist(err) && !sameEntry {
		b.diag.renamePrecheck.observe(time.Since(started))
		return protocol.NodeInfo{}, err
	}
	b.diag.renamePrecheck.observe(time.Since(started))
	started = time.Now()
	if err := renamePathOS(srcAbs, dstAbs, replace); err != nil {
		b.diag.renameSyscall.observe(time.Since(started))
		if os.IsPermission(err) {
			return protocol.NodeInfo{}, fmt.Errorf("%w: %v", errAccessDenied, err)
		}
		return protocol.NodeInfo{}, err
	}
	b.diag.renameSyscall.observe(time.Since(started))
	started = time.Now()
	b.movePathMapping(srcRel, dstRel, dstParentNodeID)
	b.invalidateEntry(srcRel)
	b.invalidateEntry(dstRel)
	b.removeCachedDirSnapshotEntry(srcParentNodeID, srcName)
	entry, err := b.refreshNodeInfo(dstRel, dstParentNodeID)
	if err != nil {
		b.invalidateDirSnapshot(dstParentNodeID)
		b.diag.renameFinalize.observe(time.Since(started))
		return protocol.NodeInfo{}, err
	}
	b.upsertCachedDirSnapshot(dstParentNodeID, entry)
	b.diag.renameFinalize.observe(time.Since(started))
	return entry, nil
}

func (b *metadataBackend) handleByID(handleID uint64) (*fileHandle, error) {
	return b.handleForSession(0, handleID)
}

func (b *metadataBackend) handleForSession(sessionID, handleID uint64) (*fileHandle, error) {
	b.mu.RLock()
	h, ok := b.handles[handleID]
	b.mu.RUnlock()
	if !ok {
		return nil, errInvalidHandle
	}
	if h.ownerSessionID != sessionID {
		return nil, errAccessDenied
	}
	return h, nil
}

func (b *metadataBackend) nodeByID(nodeID uint64) (nodeRecord, error) {
	b.mu.RLock()
	rec, ok := b.nodesByID[nodeID]
	b.mu.RUnlock()
	if !ok {
		return nodeRecord{}, os.ErrNotExist
	}
	return rec, nil
}

func (b *metadataBackend) nodeInfoForPath(relPath string, parentHint uint64) (protocol.NodeInfo, error) {
	relPath = strings.TrimPrefix(relPath, string(filepath.Separator))
	if b.isNegativeCached(relPath) {
		b.stats.negativeHits.Add(1)
		return protocol.NodeInfo{}, os.ErrNotExist
	}
	b.stats.negativeMisses.Add(1)
	if info, ok := b.cachedNodeInfo(relPath); ok {
		b.stats.attrHits.Add(1)
		resolved := b.withResolvedParent(info, relPath, parentHint)
		b.maybeWarmNode(relPath, resolved)
		return resolved, nil
	}
	b.stats.attrMisses.Add(1)
	info, err := b.refreshNodeInfo(relPath, parentHint)
	if err == nil {
		b.maybeWarmNode(relPath, info)
	}
	return info, err
}

func (b *metadataBackend) nodeInfoForSnapshotPath(relPath string, parentHint uint64) (protocol.NodeInfo, error) {
	relPath = strings.TrimPrefix(relPath, string(filepath.Separator))
	if b.isNegativeCached(relPath) {
		b.stats.negativeHits.Add(1)
		return protocol.NodeInfo{}, os.ErrNotExist
	}
	b.stats.negativeMisses.Add(1)
	if info, ok := b.cachedNodeInfo(relPath); ok {
		b.stats.attrHits.Add(1)
		return b.withResolvedParent(info, relPath, parentHint), nil
	}
	b.stats.attrMisses.Add(1)
	return b.refreshNodeInfo(relPath, parentHint)
}

func (b *metadataBackend) snapshotDir(nodeID uint64) ([]protocol.DirEntry, error) {
	if entries, ok := b.cachedDirSnapshot(nodeID); ok {
		b.stats.dirSnapshotHits.Add(1)
		return entries, nil
	}
	b.stats.dirSnapshotMisses.Add(1)
	return b.refreshDirSnapshot(nodeID)
}

func (b *metadataBackend) refreshDirSnapshot(nodeID uint64) ([]protocol.DirEntry, error) {
	started := time.Now()
	defer func() { b.diag.dirRefresh.observe(time.Since(started)) }()
	generation := b.cacheGeneration.Load()
	rec, err := b.nodeByID(nodeID)
	if err != nil {
		return nil, err
	}
	abs, err := b.secureAbsPath(rec.relPath, false)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errNotDir
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		if isNotDir(err) {
			return nil, errNotDir
		}
		return nil, err
	}
	items := make([]protocol.DirEntry, 0, len(entries))
	for _, entry := range entries {
		childRel := strings.TrimPrefix(filepath.Join(rec.relPath, entry.Name()), string(filepath.Separator))
		// Use the enumeration's own file info. A second stat per child makes
		// OpenDir of a busy directory exceed the client request timeout.
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			childInfo, err := b.nodeInfoForSnapshotPath(childRel, nodeID)
			if err != nil {
				continue
			}
			items = append(items, protocol.DirEntry{
				NodeID:   childInfo.NodeID,
				Name:     childInfo.Name,
				FileType: childInfo.FileType,
				Size:     childInfo.Size,
				Mode:     childInfo.Mode,
				ModTime:  childInfo.ModTime,
			})
			continue
		}
		fileType := protocol.FileTypeFile
		if info.IsDir() {
			fileType = protocol.FileTypeDirectory
		}
		items = append(items, protocol.DirEntry{
			NodeID:   b.ensureNode(childRel, nodeID),
			Name:     info.Name(),
			FileType: fileType,
			Size:     info.Size(),
			Mode:     uint32(info.Mode()),
			ModTime:  protocol.NowRFC3339(info.ModTime()),
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	if b.cacheGeneration.Load() == generation {
		b.mu.Lock()
		b.dirSnapshots[nodeID] = dirSnapshotEntry{entries: items, expiresAt: b.now().Add(b.cacheTTL)}
		b.mu.Unlock()
	}
	return items, nil
}

func (b *metadataBackend) refreshNodeInfo(relPath string, parentHint uint64) (protocol.NodeInfo, error) {
	generation := b.cacheGeneration.Load()
	abs, err := b.secureAbsPath(relPath, false)
	if err != nil {
		if os.IsNotExist(err) {
			b.recordNegative(relPath)
		}
		return protocol.NodeInfo{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			b.recordNegative(relPath)
			return protocol.NodeInfo{}, err
		}
		return protocol.NodeInfo{}, err
	}
	b.clearNegative(relPath)
	nodeID := b.ensureNode(relPath, parentHint)
	parentID := parentHint
	if relPath == "" {
		parentID = nodeID
	} else if parentID == 0 {
		parentPath := filepath.Dir(relPath)
		if parentPath == "." {
			parentPath = ""
		}
		parentID = b.ensureNode(parentPath, 1)
	}
	fileType := protocol.FileTypeFile
	if info.IsDir() {
		fileType = protocol.FileTypeDirectory
	}
	entry := protocol.NodeInfo{
		NodeID:       nodeID,
		ParentNodeID: parentID,
		Name:         info.Name(),
		FileType:     fileType,
		Size:         info.Size(),
		Mode:         uint32(info.Mode()),
		ModTime:      protocol.NowRFC3339(info.ModTime()),
	}
	if b.cacheGeneration.Load() == generation {
		b.mu.Lock()
		b.attrCache[relPath] = attrCacheEntry{info: entry, expiresAt: b.now().Add(b.cacheTTL)}
		b.mu.Unlock()
	}
	return entry, nil
}

func (b *metadataBackend) cachedNodeInfo(relPath string) (protocol.NodeInfo, bool) {
	b.mu.RLock()
	entry, ok := b.attrCache[relPath]
	b.mu.RUnlock()
	if !ok || !b.isFresh(entry.expiresAt) {
		if ok {
			b.mu.Lock()
			delete(b.attrCache, relPath)
			b.mu.Unlock()
		}
		return protocol.NodeInfo{}, false
	}
	return entry.info, true
}

func (b *metadataBackend) cachedDirSnapshot(nodeID uint64) ([]protocol.DirEntry, bool) {
	b.mu.RLock()
	snapshot, ok := b.dirSnapshots[nodeID]
	b.mu.RUnlock()
	if !ok || !b.isFresh(snapshot.expiresAt) {
		if ok {
			b.mu.Lock()
			delete(b.dirSnapshots, nodeID)
			b.mu.Unlock()
		}
		return nil, false
	}
	return snapshot.entries, true
}

func (b *metadataBackend) isNegativeCached(relPath string) bool {
	b.mu.RLock()
	entry, ok := b.negativeCache[relPath]
	b.mu.RUnlock()
	if !ok {
		return false
	}
	if !b.isFresh(entry.expiresAt) {
		b.mu.Lock()
		delete(b.negativeCache, relPath)
		b.mu.Unlock()
		return false
	}
	return true
}

func (b *metadataBackend) recordNegative(relPath string) {
	b.mu.Lock()
	b.negativeCache[relPath] = negativeCacheEntry{expiresAt: b.now().Add(b.cacheTTL)}
	b.mu.Unlock()
}

func (b *metadataBackend) clearNegative(relPath string) {
	b.mu.Lock()
	delete(b.negativeCache, relPath)
	b.mu.Unlock()
}

func (b *metadataBackend) withResolvedParent(info protocol.NodeInfo, relPath string, parentHint uint64) protocol.NodeInfo {
	if relPath == "" {
		info.ParentNodeID = info.NodeID
		return info
	}
	if parentHint != 0 {
		info.ParentNodeID = parentHint
		return info
	}
	parentPath := filepath.Dir(relPath)
	if parentPath == "." {
		parentPath = ""
	}
	info.ParentNodeID = b.ensureNode(parentPath, 1)
	return info
}

func (b *metadataBackend) prefetchRoot() error {
	b.stats.rootPrefetches.Add(1)
	entries, err := b.refreshDirSnapshot(b.RootNodeID())
	if err != nil {
		return err
	}
	jobs := []prefetchJob{{priority: prefetchPriorityNormal, kind: prefetchJobDirSnapshot, nodeID: b.RootNodeID(), relPath: ""}}
	for _, entry := range entries {
		if b.profile.IsHotDir(entry.Name) && entry.FileType == protocol.FileTypeDirectory {
			b.stats.hotDirPrefetches.Add(1)
			jobs = append(jobs, prefetchJob{priority: prefetchPriorityHigh, kind: prefetchJobDirSnapshot, nodeID: entry.NodeID, relPath: entry.Name})
		}
		if b.profile.IsSmallFileCandidate(entry.Name, protocol.NodeInfo{FileType: entry.FileType, Size: entry.Size, Name: entry.Name}) {
			b.stats.hotFilePrefetches.Add(1)
			jobs = append(jobs, prefetchJob{priority: prefetchPriorityHigh, kind: prefetchJobSmallFile, nodeID: entry.NodeID, relPath: entry.Name})
		}
	}
	b.runPrefetchJobs(jobs)
	return nil
}

func (b *metadataBackend) maybeWarmNode(relPath string, info protocol.NodeInfo) {
	jobs := make([]prefetchJob, 0, 2)
	if info.FileType == protocol.FileTypeDirectory && b.profile.IsHotDir(info.Name) {
		b.stats.hotDirPrefetches.Add(1)
		jobs = append(jobs, prefetchJob{priority: prefetchPriorityHigh, kind: prefetchJobDirSnapshot, nodeID: info.NodeID, relPath: relPath})
	}
	if b.profile.IsSmallFileCandidate(relPath, info) {
		b.stats.hotFilePrefetches.Add(1)
		jobs = append(jobs, prefetchJob{priority: prefetchPriorityHigh, kind: prefetchJobSmallFile, nodeID: info.NodeID, relPath: relPath})
	}
	b.runPrefetchJobs(jobs)
}

func (b *metadataBackend) maybeWarmDir(nodeID uint64) {
	rec, err := b.nodeByID(nodeID)
	if err != nil {
		return
	}
	base := filepath.Base(rec.relPath)
	if rec.relPath == "" {
		base = ""
	}
	if base == "" || b.profile.IsHotDir(base) {
		b.runPrefetchJobs([]prefetchJob{{priority: prefetchPriorityNormal, kind: prefetchJobDirSnapshot, nodeID: nodeID, relPath: rec.relPath}})
	}
}

func (b *metadataBackend) runPrefetchJobs(jobs []prefetchJob) {
	if len(jobs) == 0 {
		return
	}
	for _, priority := range []prefetchPriority{prefetchPriorityHigh, prefetchPriorityNormal} {
		for _, job := range jobs {
			if job.priority != priority {
				continue
			}
			if priority == prefetchPriorityHigh {
				b.stats.highPriorityPrefetches.Add(1)
			} else {
				b.stats.normalPriorityPrefetches.Add(1)
			}
			switch job.kind {
			case prefetchJobDirSnapshot:
				_, _ = b.snapshotDir(job.nodeID)
			case prefetchJobSmallFile:
				_, _, _ = b.loadSmallFileCache(job.relPath)
			}
		}
	}
}

func (b *metadataBackend) loadSmallFileCache(relPath string) ([]byte, bool, error) {
	generation := b.cacheGeneration.Load()
	if data, ok := b.cachedSmallFileData(relPath); ok {
		return data, true, nil
	}
	info, ok := b.cachedNodeInfo(relPath)
	if !ok {
		parentPath := filepath.Dir(relPath)
		if parentPath == "." {
			parentPath = ""
		}
		parentID := b.ensureNode(parentPath, 1)
		var err error
		info, err = b.refreshNodeInfo(relPath, parentID)
		if err != nil {
			return nil, false, err
		}
	}
	if !b.profile.IsSmallFileCandidate(relPath, info) {
		return nil, false, nil
	}
	abs, err := b.secureAbsPath(relPath, false)
	if err != nil {
		return nil, false, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, false, err
	}
	if b.cacheGeneration.Load() == generation {
		b.mu.Lock()
		b.smallFileCache[relPath] = smallFileCacheEntry{data: append([]byte(nil), data...), expiresAt: b.now().Add(b.cacheTTL)}
		b.mu.Unlock()
	}
	b.stats.smallFilePrefetches.Add(1)
	return append([]byte(nil), data...), true, nil
}

func (b *metadataBackend) cachedSmallFileData(relPath string) ([]byte, bool) {
	b.mu.RLock()
	entry, ok := b.smallFileCache[relPath]
	b.mu.RUnlock()
	if !ok || !b.isFresh(entry.expiresAt) {
		if ok {
			b.mu.Lock()
			delete(b.smallFileCache, relPath)
			b.mu.Unlock()
		}
		return nil, false
	}
	return append([]byte(nil), entry.data...), true
}

func (b *metadataBackend) ensureNode(relPath string, parentHint uint64) uint64 {
	relPath = strings.TrimPrefix(relPath, string(filepath.Separator))
	b.mu.RLock()
	if id, ok := b.nodesByPath[relPath]; ok {
		b.mu.RUnlock()
		return id
	}
	b.mu.RUnlock()

	if relPath == "" {
		return 1
	}
	if parentHint == 0 {
		parentPath := filepath.Dir(relPath)
		if parentPath == "." {
			parentPath = ""
		}
		parentHint = b.ensureNode(parentPath, 1)
	}
	id := b.nextNodeID.Add(1)
	b.mu.Lock()
	defer b.mu.Unlock()
	if existing, ok := b.nodesByPath[relPath]; ok {
		return existing
	}
	b.nodesByPath[relPath] = id
	b.nodesByID[id] = nodeRecord{id: id, parentID: parentHint, relPath: relPath}
	return id
}

func (b *metadataBackend) movePathMapping(srcRel, dstRel string, dstParentID uint64) {
	b.cacheGeneration.Add(1)
	b.mu.Lock()
	srcPrefix := srcRel + string(filepath.Separator)
	dstPrefix := dstRel + string(filepath.Separator)

	for path, id := range b.nodesByPath {
		if path == dstRel || strings.HasPrefix(path, dstPrefix) {
			delete(b.nodesByPath, path)
			delete(b.nodesByID, id)
		}
	}
	moved := make(map[string]uint64)
	for path, id := range b.nodesByPath {
		if path != srcRel && !strings.HasPrefix(path, srcPrefix) {
			continue
		}
		suffix := strings.TrimPrefix(path, srcRel)
		newPath := dstRel + suffix
		delete(b.nodesByPath, path)
		rec := b.nodesByID[id]
		rec.relPath = newPath
		if path == srcRel {
			rec.parentID = dstParentID
		}
		b.nodesByID[id] = rec
		moved[newPath] = id
	}
	for path, id := range moved {
		b.nodesByPath[path] = id
	}
	for path := range b.attrCache {
		if path == srcRel || path == dstRel || strings.HasPrefix(path, srcPrefix) || strings.HasPrefix(path, dstPrefix) {
			delete(b.attrCache, path)
		}
	}
	for path := range b.negativeCache {
		if path == srcRel || path == dstRel || strings.HasPrefix(path, srcPrefix) || strings.HasPrefix(path, dstPrefix) {
			delete(b.negativeCache, path)
		}
	}
	for path := range b.smallFileCache {
		if path == srcRel || path == dstRel || strings.HasPrefix(path, srcPrefix) || strings.HasPrefix(path, dstPrefix) {
			delete(b.smallFileCache, path)
		}
	}
	handles := make([]*fileHandle, 0, len(b.handles))
	for _, h := range b.handles {
		handles = append(handles, h)
	}
	b.mu.Unlock()
	for _, h := range handles {
		h.mu.Lock()
		if (h.relPath == dstRel || strings.HasPrefix(h.relPath, dstPrefix)) &&
			h.relPath != srcRel && !strings.HasPrefix(h.relPath, srcPrefix) {
			h.pathDetached = true
		}
		if h.relPath == srcRel || strings.HasPrefix(h.relPath, srcPrefix) {
			h.relPath = dstRel + strings.TrimPrefix(h.relPath, srcRel)
			if h.relPath == dstRel {
				h.parentID = dstParentID
			}
		}
		h.mu.Unlock()
	}
}

func (b *metadataBackend) removePathMapping(relPath string) {
	b.cacheGeneration.Add(1)
	b.mu.Lock()
	defer b.mu.Unlock()
	if id, ok := b.nodesByPath[relPath]; ok {
		delete(b.nodesByPath, relPath)
		delete(b.nodesByID, id)
	}
	delete(b.attrCache, relPath)
	delete(b.negativeCache, relPath)
	delete(b.smallFileCache, relPath)
}

func dirEntryFromNodeInfo(info protocol.NodeInfo) protocol.DirEntry {
	return protocol.DirEntry{
		NodeID:   info.NodeID,
		Name:     info.Name,
		FileType: info.FileType,
		Size:     info.Size,
		Mode:     info.Mode,
		ModTime:  info.ModTime,
	}
}

func (b *metadataBackend) upsertCachedDirSnapshot(parentID uint64, info protocol.NodeInfo) {
	started := time.Now()
	defer func() { b.diag.dirPatch.observe(time.Since(started)) }()
	if parentID == 0 {
		return
	}
	entry := dirEntryFromNodeInfo(info)
	b.mu.Lock()
	defer b.mu.Unlock()
	snapshot, ok := b.dirSnapshots[parentID]
	if !ok || !b.isFresh(snapshot.expiresAt) {
		return
	}
	entries := append([]protocol.DirEntry(nil), snapshot.entries...)
	idx := sort.Search(len(entries), func(i int) bool { return entries[i].Name >= entry.Name })
	if idx < len(entries) && entries[idx].Name == entry.Name {
		entries[idx] = entry
	} else {
		entries = append(entries, protocol.DirEntry{})
		copy(entries[idx+1:], entries[idx:])
		entries[idx] = entry
	}
	snapshot.entries = entries
	snapshot.expiresAt = b.now().Add(b.cacheTTL)
	b.dirSnapshots[parentID] = snapshot
}

func (b *metadataBackend) removeCachedDirSnapshotEntry(parentID uint64, name string) {
	started := time.Now()
	defer func() { b.diag.dirPatch.observe(time.Since(started)) }()
	if parentID == 0 || name == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	snapshot, ok := b.dirSnapshots[parentID]
	if !ok || !b.isFresh(snapshot.expiresAt) {
		return
	}
	idx := sort.Search(len(snapshot.entries), func(i int) bool { return snapshot.entries[i].Name >= name })
	if idx >= len(snapshot.entries) || snapshot.entries[idx].Name != name {
		return
	}
	entries := append([]protocol.DirEntry(nil), snapshot.entries[:idx]...)
	entries = append(entries, snapshot.entries[idx+1:]...)
	snapshot.entries = entries
	snapshot.expiresAt = b.now().Add(b.cacheTTL)
	b.dirSnapshots[parentID] = snapshot
}

func (b *metadataBackend) refreshNodeInfoAndPatchParent(relPath string, parentID uint64) {
	entry, err := b.refreshNodeInfo(relPath, parentID)
	if err != nil {
		b.invalidateDirSnapshot(parentID)
		return
	}
	b.upsertCachedDirSnapshot(parentID, entry)
}

func (b *metadataBackend) invalidateDirSnapshot(nodeID uint64) {
	if nodeID == 0 {
		return
	}
	b.mu.Lock()
	delete(b.dirSnapshots, nodeID)
	b.mu.Unlock()
}

func (b *metadataBackend) invalidateEntry(relPath string) {
	relPath = strings.TrimPrefix(relPath, string(filepath.Separator))
	b.mu.Lock()
	delete(b.attrCache, relPath)
	delete(b.negativeCache, relPath)
	delete(b.smallFileCache, relPath)
	b.mu.Unlock()
}

func (b *metadataBackend) invalidatePath(relPath string, parentID uint64) {
	b.cacheGeneration.Add(1)
	relPath = strings.TrimPrefix(relPath, string(filepath.Separator))
	b.mu.Lock()
	delete(b.attrCache, relPath)
	delete(b.negativeCache, relPath)
	delete(b.smallFileCache, relPath)
	if parentID != 0 {
		delete(b.dirSnapshots, parentID)
	}
	if relPath == "" {
		delete(b.dirSnapshots, 1)
	}
	b.mu.Unlock()
}

func (b *metadataBackend) externalPathIdentity(relPath string) (nodeID, parentID uint64) {
	relPath = filepath.FromSlash(cleanEventPath(relPath))
	parentPath := filepath.Dir(relPath)
	if parentPath == "." {
		parentPath = ""
	}
	b.mu.RLock()
	nodeID = b.nodesByPath[relPath]
	parentID = b.nodesByPath[parentPath]
	b.mu.RUnlock()
	return nodeID, parentID
}

func (b *metadataBackend) invalidateExternalPath(relPath string, deleted bool) {
	b.cacheGeneration.Add(1)
	relPath = filepath.FromSlash(cleanEventPath(relPath))
	parentPath := filepath.Dir(relPath)
	if parentPath == "." {
		parentPath = ""
	}
	prefix := relPath + string(filepath.Separator)

	var affectedHandles []*fileHandle
	b.mu.Lock()
	parentID := b.nodesByPath[parentPath]
	delete(b.attrCache, relPath)
	delete(b.negativeCache, relPath)
	delete(b.smallFileCache, relPath)
	if parentID != 0 {
		delete(b.dirSnapshots, parentID)
	}
	if deleted {
		for path, id := range b.nodesByPath {
			if path != relPath && !strings.HasPrefix(path, prefix) {
				continue
			}
			delete(b.nodesByPath, path)
			delete(b.nodesByID, id)
			delete(b.attrCache, path)
			delete(b.negativeCache, path)
			delete(b.smallFileCache, path)
		}
		for _, handle := range b.handles {
			affectedHandles = append(affectedHandles, handle)
		}
	}
	b.mu.Unlock()
	for _, handle := range affectedHandles {
		handle.mu.Lock()
		if handle.relPath == relPath || strings.HasPrefix(handle.relPath, prefix) {
			handle.pathDetached = true
		}
		handle.mu.Unlock()
	}
}

func (b *metadataBackend) absPath(relPath string) string {
	if relPath == "" {
		return b.rootPath
	}
	return filepath.Join(b.rootPath, relPath)
}

func (b *metadataBackend) secureAbsPath(relPath string, allowMissingFinal bool) (string, error) {
	candidate := b.absPath(relPath)
	// A missing single-component name cannot be a symlink yet, so it cannot
	// point outside the root. An existing name still needs the symlink walk:
	// overwrite-create would otherwise follow a root symlink and truncate the
	// outside target.
	if allowMissingFinal && isValidSingleName(relPath) {
		if _, statErr := os.Lstat(candidate); os.IsNotExist(statErr) {
			return candidate, nil
		}
	}
	lexicalRel, err := filepath.Rel(b.rootPath, candidate)
	if err != nil || lexicalRel == ".." || strings.HasPrefix(lexicalRel, ".."+string(filepath.Separator)) || filepath.IsAbs(lexicalRel) {
		return "", errAccessDenied
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err == nil {
		if !pathWithinRoot(b.resolvedRoot, resolved) {
			return "", errAccessDenied
		}
		return resolved, nil
	}
	if !allowMissingFinal || !os.IsNotExist(err) {
		return "", err
	}
	resolvedParent, parentErr := filepath.EvalSymlinks(filepath.Dir(candidate))
	if parentErr != nil {
		return "", parentErr
	}
	if !pathWithinRoot(b.resolvedRoot, resolvedParent) {
		return "", errAccessDenied
	}
	return candidate, nil
}

func pathWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (b *metadataBackend) isFresh(expiresAt time.Time) bool {
	return !b.now().After(expiresAt)
}

func isValidSingleName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.Contains(name, "/") && !strings.Contains(name, string(filepath.Separator))
}

func isNotExist(err error) bool {
	return err != nil && os.IsNotExist(err)
}

func isNotDir(err error) bool {
	return errors.Is(err, errNotDir) || (err != nil && strings.Contains(strings.ToLower(err.Error()), "not a directory"))
}

func isDir(err error) bool {
	return errors.Is(err, errIsDir) || (err != nil && strings.Contains(strings.ToLower(err.Error()), "is a directory"))
}

type HandleSnapshot struct {
	NodeID        uint64
	ParentNodeID  uint64
	RelPath       string
	Name          string
	DeleteOnClose bool
	Size          int64
}

func (b *metadataBackend) HandleSnapshot(handleID uint64) (HandleSnapshot, error) {
	return b.HandleSnapshotForSession(0, handleID)
}

func (b *metadataBackend) HandleSnapshotForSession(sessionID, handleID uint64) (HandleSnapshot, error) {
	h, err := b.handleForSession(sessionID, handleID)
	if err != nil {
		return HandleSnapshot{}, err
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed {
		return HandleSnapshot{}, errInvalidHandle
	}
	return HandleSnapshot{
		NodeID:        h.nodeID,
		ParentNodeID:  h.parentID,
		RelPath:       h.relPath,
		Name:          filepath.Base(h.relPath),
		DeleteOnClose: h.deleteOnClose,
		Size:          h.size,
	}, nil
}

func (b *metadataBackend) RelPathByNodeID(nodeID uint64) (string, error) {
	rec, err := b.nodeByID(nodeID)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(rec.relPath), nil
}

func (b *metadataBackend) SnapshotSubtree(nodeID uint64, recursive bool) ([]protocol.SnapshotEntry, error) {
	rec, err := b.nodeByID(nodeID)
	if err != nil {
		return nil, err
	}
	rootInfo, err := b.GetAttr(nodeID)
	if err != nil {
		return nil, err
	}
	entries := []protocol.SnapshotEntry{{RelativePath: "", Entry: rootInfo}}
	if rootInfo.FileType != protocol.FileTypeDirectory {
		return entries, nil
	}
	baseAbs, err := b.secureAbsPath(rec.relPath, false)
	if err != nil {
		return nil, err
	}
	var walk func(currentRel string, currentNodeID uint64) error
	walk = func(currentRel string, currentNodeID uint64) error {
		currentAbs, err := b.secureAbsPath(currentRel, false)
		if err != nil {
			return err
		}
		dirEntries, err := os.ReadDir(currentAbs)
		if err != nil {
			return err
		}
		for _, dirEntry := range dirEntries {
			if len(entries) >= maxSnapshotEntries {
				return fmt.Errorf("snapshot exceeds %d entries", maxSnapshotEntries)
			}
			childRel := strings.TrimPrefix(filepath.Join(currentRel, dirEntry.Name()), string(filepath.Separator))
			childInfo, err := b.nodeInfoForPath(childRel, currentNodeID)
			if err != nil {
				return err
			}
			childAbs, err := b.secureAbsPath(childRel, false)
			if err != nil {
				return err
			}
			relToRoot, err := filepath.Rel(baseAbs, childAbs)
			if err != nil {
				return err
			}
			relToRoot = filepath.ToSlash(relToRoot)
			entries = append(entries, protocol.SnapshotEntry{RelativePath: relToRoot, Entry: childInfo})
			if recursive && dirEntry.IsDir() {
				if err := walk(childRel, childInfo.NodeID); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(rec.relPath, nodeID); err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].RelativePath < entries[j].RelativePath })
	return entries, nil
}

func (b *metadataBackend) RecoverFileHandle(nodeID uint64, writable, deleteOnClose bool) (uint64, int64, error) {
	return b.RecoverFileHandleForSession(0, 0, nodeID, writable, deleteOnClose)
}

func (b *metadataBackend) RecoverFileHandleForSession(sessionID, previousHandleID, nodeID uint64, writable, deleteOnClose bool) (uint64, int64, error) {
	b.recoveryMu.Lock()
	defer b.recoveryMu.Unlock()

	key := recoveredHandleKey{sessionID: sessionID, previousHandleID: previousHandleID}
	if previousHandleID != 0 {
		b.mu.RLock()
		recoveredHandleID, recovered := b.recoveredHandles[key]
		recoveredHandle := b.handles[recoveredHandleID]
		b.mu.RUnlock()
		if recovered && recoveredHandle != nil && recoveredHandle.ownerSessionID == sessionID {
			recoveredHandle.mu.Lock()
			defer recoveredHandle.mu.Unlock()
			if !recoveredHandle.closed {
				if deleteOnClose {
					recoveredHandle.deleteOnClose = true
				}
				return recoveredHandle.id, recoveredHandle.size, nil
			}
		}
	}
	if previousHandleID != 0 {
		if err := b.CloseHandleForSession(sessionID, previousHandleID); err != nil &&
			!errors.Is(err, errInvalidHandle) && !errors.Is(err, errAccessDenied) {
			return 0, 0, err
		}
	}
	handleID, size, err := b.OpenFileForSession(sessionID, nodeID, writable, false)
	if err != nil {
		return 0, 0, err
	}
	if deleteOnClose {
		if err := b.SetDeleteOnCloseForSession(sessionID, handleID, true); err != nil {
			_ = b.CloseHandleForSession(sessionID, handleID)
			return 0, 0, err
		}
	}
	if previousHandleID != 0 {
		b.mu.Lock()
		b.recoveredHandles[key] = handleID
		b.mu.Unlock()
	}
	return handleID, size, nil
}

func (b *metadataBackend) RevalidateNode(nodeID uint64) (protocol.RevalidateEntry, error) {
	rec, err := b.nodeByID(nodeID)
	if err != nil {
		if os.IsNotExist(err) {
			return protocol.RevalidateEntry{NodeID: nodeID, Exists: false}, nil
		}
		return protocol.RevalidateEntry{}, err
	}
	entry, err := b.nodeInfoForPath(rec.relPath, rec.parentID)
	if err != nil {
		if os.IsNotExist(err) {
			b.removePathMapping(rec.relPath)
			return protocol.RevalidateEntry{NodeID: nodeID, Exists: false}, nil
		}
		return protocol.RevalidateEntry{}, err
	}
	return protocol.RevalidateEntry{NodeID: nodeID, Exists: true, Entry: entry}, nil
}
