package server

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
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
	recoveredFrom  uint64
	id             uint64
	ownerSessionID uint64
	nodeID         uint64
	entries        []protocol.DirEntry
}

type fileHandle struct {
	recoveredFrom  uint64
	mu             sync.RWMutex
	id             uint64
	ownerSessionID uint64
	nodeID         uint64
	parentID       uint64
	relPath        string
	file           *os.File
	identity       os.FileInfo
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
	fileRoot     *os.Root // held only while the server is accepting and draining requests
	now          func() time.Time
	cacheTTL     time.Duration

	nextNodeID      atomic.Uint64
	nextCursorID    atomic.Uint64
	nextHandleID    atomic.Uint64
	cacheGeneration atomic.Uint64
	recoveryMu      sync.Mutex

	stats        metadataCacheStats
	profile      workspaceProfile
	extraIgnores sync.Map
	diag         metadataDiagnostics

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
	// Keep 1 as the stable root. Give every backend a fresh number space
	// so even in-flight references cannot alias new objects after restart.
	var seed [8]byte
	_, _ = rand.Read(seed[:])
	base := binary.LittleEndian.Uint64(seed[:]) >> 1
	b.nextNodeID.Store(base + 1)
	b.nextCursorID.Store(base + 1000)
	b.nextHandleID.Store(base + 2000)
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

func (b *metadataBackend) AddIgnoreDirs(names []string) {
	for _, name := range names {
		name = sanitizeIgnoreDir(name)
		if name == "" || b.profile.IsHotDir(name) {
			continue
		}
		b.extraIgnores.Store(name, struct{}{})
	}
}

func (b *metadataBackend) IsIgnoredDir(name string) bool {
	if b.profile.IsIgnoredDir(name) {
		return true
	}
	_, ok := b.extraIgnores.Load(name)
	return ok
}

func (b *metadataBackend) ProfileInfo() protocol.WorkspaceProfile {
	info := b.profile.Info()
	extras := map[string]struct{}{}
	for _, name := range info.IgnoreDirs {
		extras[name] = struct{}{}
	}
	b.extraIgnores.Range(func(key, _ any) bool {
		name, ok := key.(string)
		if ok && name != "" && !b.profile.IsHotDir(name) {
			extras[name] = struct{}{}
		}
		return true
	})
	info.IgnoreDirs = sortedSetKeys(extras)
	return info
}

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

func (b *metadataBackend) childNames(parentRel string, requested ...string) ([]string, error) {
	var dir *os.File
	var err error
	if b.fileRoot != nil && parentRel == "" {
		dir, err = b.fileRoot.Open(".")
	}
	if dir == nil {
		parentAbs, resolveErr := b.secureAbsPath(parentRel, false)
		if resolveErr != nil {
			return nil, resolveErr
		}
		dir, err = os.Open(parentAbs)
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if names, ok := indexedChildNames(dir, requested); ok {
		return names, nil
	}
	// Matching needs neither per-entry metadata nor sorted names.
	return dir.Readdirnames(-1)
}

func matchChildName(names []string, requested string) (string, error) {
	match := ""
	for _, name := range names {
		if !strings.EqualFold(name, requested) {
			continue
		}
		if match != "" && match != name {
			return "", errAccessDenied
		}
		match = name
	}
	if match == "" {
		return "", os.ErrNotExist
	}
	return match, nil
}

func (b *metadataBackend) caseInsensitiveChildName(parentRel, requested string) (string, error) {
	names, err := b.childNames(parentRel, requested)
	if err != nil {
		return "", err
	}
	return matchChildName(names, requested)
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
	cursor, ok := b.cursors[cursorID]
	if !ok {
		return os.ErrNotExist
	}
	delete(b.recoveredCursors, recoveredCursorKey{cursor.ownerSessionID, cursor.recoveredFrom})
	delete(b.cursors, cursorID)
	return nil
}

// Bound the number examined per cache on each tick. Go map iteration starts
// at a varying position, so a large cold cache is reclaimed over several ticks.
// All cache lookups independently check expiry before returning an entry.
const pruneBatch = 1024

func (b *metadataBackend) pruneExpiredCaches(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	started := time.Now()
	defer func() { b.diag.cachePrune.observe(time.Since(started)) }()
	pruneExpired(b.attrCache, now, func(e attrCacheEntry) time.Time { return e.expiresAt })
	pruneExpired(b.negativeCache, now, func(e negativeCacheEntry) time.Time { return e.expiresAt })
	pruneExpired(b.dirSnapshots, now, func(e dirSnapshotEntry) time.Time { return e.expiresAt })
	pruneExpired(b.smallFileCache, now, func(e smallFileCacheEntry) time.Time { return e.expiresAt })
}

func pruneExpired[K comparable, V any](entries map[K]V, now time.Time, expiry func(V) time.Time) {
	remaining := pruneBatch
	for key, entry := range entries {
		if now.After(expiry(entry)) {
			delete(entries, key)
		}
		remaining--
		if remaining == 0 {
			break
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
	delete(b.recoveredCursors, recoveredCursorKey{sessionID, cursor.recoveredFrom})
	return nil
}

func (b *metadataBackend) RecoverDirCursorForSession(sessionID, previousDirCursorID, nodeID uint64) (uint64, error) {
	b.recoveryMu.Lock()
	defer b.recoveryMu.Unlock()

	key := recoveredCursorKey{sessionID: sessionID, previousDirCursorID: previousDirCursorID}
	if previousDirCursorID != 0 {
		b.mu.Lock()
		recoveredCursorID, recovered := b.recoveredCursors[key]
		recoveredCursor, ok := b.cursors[recoveredCursorID]
		if recovered && ok && recoveredCursor.ownerSessionID == sessionID {
			b.mu.Unlock()
			if recoveredCursor.nodeID != nodeID {
				return 0, errInvalidHandle
			}
			return recoveredCursorID, nil
		}
		// Keep the original snapshot so a resumed cookie is still meaningful.
		if cursor, exists := b.cursors[previousDirCursorID]; exists {
			defer b.mu.Unlock()
			if cursor.ownerSessionID != sessionID || cursor.nodeID != nodeID {
				return 0, errInvalidHandle
			}
			delete(b.cursors, previousDirCursorID)
			delete(b.recoveredCursors, recoveredCursorKey{sessionID, cursor.recoveredFrom})
			cursor.id = b.nextCursorID.Add(1)
			cursor.recoveredFrom = previousDirCursorID
			b.cursors[cursor.id] = cursor
			b.recoveredCursors[key] = cursor.id
			return cursor.id, nil
		}
		b.mu.Unlock()
	}
	cursorID, err := b.OpenDirForSession(sessionID, nodeID)
	if err != nil {
		return 0, err
	}
	if previousDirCursorID != 0 {
		b.mu.Lock()
		cursor, ok := b.cursors[cursorID]
		if !ok {
			b.mu.Unlock()
			return 0, errInvalidHandle
		}
		cursor.recoveredFrom = previousDirCursorID
		b.cursors[cursorID] = cursor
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

func (b *metadataBackend) openNodeFile(relPath string, writable, truncate bool) (*os.File, error) {
	// Root.Open resolves and opens relative to the pinned workspace directory
	// in one operation. Fall back for links with absolute in-tree targets and
	// to preserve existing error mapping. Mutations use the checked path below.
	if !writable && b.fileRoot != nil && relPath != "" {
		start := time.Now()
		f, err := b.fileRoot.Open(relPath)
		b.diag.openSyscall.observe(time.Since(start))
		if err == nil {
			return f, nil
		}
	}
	started := time.Now()
	abs, err := b.secureAbsPath(relPath, false)
	b.diag.openPath.observe(time.Since(started))
	if err != nil {
		return nil, err
	}
	flags := os.O_RDONLY
	if writable {
		flags = os.O_RDWR
		if truncate {
			flags |= os.O_TRUNC
		}
	}
	started = time.Now()
	f, err := openFileShared(abs, flags, 0)
	b.diag.openSyscall.observe(time.Since(started))
	if err != nil {
		// Windows can reject a directory before returning a handle.
		if info, statErr := os.Stat(abs); statErr == nil && info.IsDir() {
			return nil, errIsDir
		}
		if os.IsPermission(err) {
			return nil, errAccessDenied
		}
		return nil, err
	}
	return f, nil
}

func (b *metadataBackend) OpenFileForSession(sessionID, nodeID uint64, writable, truncate bool) (uint64, int64, error) {
	rec, err := b.nodeByID(nodeID)
	if err != nil {
		return 0, 0, err
	}
	f, err := b.openNodeFile(rec.relPath, writable, truncate)
	if err != nil {
		return 0, 0, err
	}
	started := time.Now()
	identity, err := f.Stat()
	b.diag.openStat.observe(time.Since(started))
	if err != nil {
		_ = f.Close()
		return 0, 0, err
	}
	if identity.IsDir() {
		_ = f.Close()
		return 0, 0, errIsDir
	}
	currentSize := identity.Size()
	handleID := b.nextHandleID.Add(1)
	b.mu.Lock()
	b.handles[handleID] = &fileHandle{id: handleID, ownerSessionID: sessionID, nodeID: nodeID, parentID: rec.parentID, relPath: rec.relPath, file: f, identity: identity, size: currentSize, writable: writable}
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
	identity, err := f.Stat()
	if err != nil {
		_ = f.Close()
		b.invalidatePath(relPath, parentNodeID)
		return protocol.NodeInfo{}, 0, err
	}
	nodeID := b.ensureNode(relPath, parentNodeID)
	handleID := b.nextHandleID.Add(1)
	// The newly opened handle already supplied authoritative attributes.
	// Publish the creation and its cache entry together, without reopening it.
	entry := nodeInfoFromStat(nodeID, parentNodeID, identity)
	entry.Name = filepath.Base(relPath)
	b.mu.Lock()
	b.cacheGeneration.Add(1)
	b.handles[handleID] = &fileHandle{id: handleID, ownerSessionID: sessionID, nodeID: nodeID, parentID: parentNodeID, relPath: relPath, file: f, identity: identity, size: identity.Size(), writable: true}
	delete(b.smallFileCache, relPath)
	b.publishEntryLocked(relPath, entry)
	b.mu.Unlock()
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
	if !h.writable && !h.pathDetached {
		entry, ok := b.cachedSmallFile(h.relPath)
		if ok && os.SameFile(h.identity, entry.identity) {
			b.stats.smallFileHits.Add(1)
		} else {
			b.stats.smallFileMisses.Add(1)
			// Fill from the already opened handle. Reopening its path can
			// switch files after an external editor replaces the name.
			ok = false
			if b.profile.IsSmallFileCandidate(h.relPath, protocol.NodeInfo{FileType: protocol.FileTypeFile, Size: h.size}) {
				entry, ok, _ = b.cacheOpenFile(h.relPath, h.file, b.cacheGeneration.Load())
			}
		}
		if ok {
			if offset >= int64(len(entry.data)) {
				return []byte{}, true, nil
			}
			end := int64(len(entry.data))
			if length != 0 {
				end = min(end, offset+int64(length))
			}
			return append([]byte(nil), entry.data[offset:end]...), end == int64(len(entry.data)), nil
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
	if !h.pathDetached {
		b.invalidateEntry(h.relPath)
	}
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
	if h.pathDetached {
		return nil
	}
	info, err := h.file.Stat()
	if err != nil {
		b.invalidateDirSnapshot(h.parentID)
		return err
	}
	entry := nodeInfoFromStat(h.nodeID, h.parentID, info)
	entry.Name = filepath.Base(h.relPath)
	b.mu.Lock()
	b.publishEntryLocked(h.relPath, entry)
	b.mu.Unlock()
	return nil
}

func (b *metadataBackend) publishEntryLocked(relPath string, entry protocol.NodeInfo) {
	if b.nodesByPath[relPath] != entry.NodeID {
		return
	}
	delete(b.negativeCache, relPath)
	b.attrCache[relPath] = attrCacheEntry{info: entry, expiresAt: b.now().Add(b.cacheTTL)}
	b.upsertCachedDirSnapshotLocked(entry.ParentNodeID, entry)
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
	if !h.pathDetached {
		b.invalidateEntry(h.relPath)
		b.refreshNodeInfoAndPatchParent(h.relPath, h.parentID)
	}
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
	_, err := b.closeHandleForSession(sessionID, handleID)
	return err
}

func (b *metadataBackend) closeHandleForSession(sessionID, handleID uint64) (bool, error) {
	b.mu.Lock()
	h, ok := b.handles[handleID]
	if !ok {
		b.mu.Unlock()
		return false, errInvalidHandle
	}
	if h.ownerSessionID != sessionID {
		b.mu.Unlock()
		return false, errAccessDenied
	}
	delete(b.handles, handleID)
	delete(b.recoveredHandles, recoveredHandleKey{sessionID, h.recoveredFrom})
	b.mu.Unlock()

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false, errInvalidHandle
	}
	var deleted bool
	var deleteErr error
	if h.deleteOnClose && !h.pathDetached {
		// Keep the original object alive while validating the name, so the
		// filesystem cannot reuse its ID for a replacement.
		var abs string
		abs, deleteErr = b.secureAbsPath(h.relPath, false)
		if deleteErr == nil {
			deleted, deleteErr = removeSameFile(abs, h.identity)
		}
	}
	h.closed = true
	if err := h.file.Close(); err != nil {
		return false, err
	}
	if h.deleteOnClose {
		if !deleted {
			if !h.pathDetached {
				b.invalidatePath(h.relPath, h.parentID)
			}
			if os.IsNotExist(deleteErr) {
				deleteErr = nil
			}
			return false, deleteErr
		}
		b.removePathMapping(h.relPath)
		b.invalidateEntry(h.relPath)
		b.removeCachedDirSnapshotEntry(h.parentID, filepath.Base(h.relPath))
		b.recordNegative(h.relPath)
		return true, nil
	}
	if h.writable && !h.metadataFresh && !h.pathDetached {
		b.invalidateEntry(h.relPath)
		b.refreshNodeInfoAndPatchParent(h.relPath, h.parentID)
	}
	return false, nil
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
	names, err := b.childNames(srcParent.relPath, srcName, dstName)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	actualSrcName, err := matchChildName(names, srcName)
	if err != nil {
		return protocol.NodeInfo{}, err
	}
	srcName = actualSrcName
	if srcParentNodeID != dstParentNodeID {
		names, err = b.childNames(dstParent.relPath, dstName)
		if err != nil {
			return protocol.NodeInfo{}, err
		}
	}
	actualDstName, dstLookupErr := matchChildName(names, dstName)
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
	srcInfo, err := os.Stat(srcAbs)
	if err != nil {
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
	b.movePathMapping(srcRel, dstRel, dstParentNodeID, srcInfo.IsDir())
	if srcRel == dstRel {
		b.invalidateEntry(srcRel)
	}
	b.removeCachedDirSnapshotEntry(srcParentNodeID, srcName)
	entry, err := b.refreshRenamedNode(dstRel, dstAbs, dstParentNodeID)
	if err != nil {
		b.invalidateDirSnapshot(dstParentNodeID)
		b.diag.renameFinalize.observe(time.Since(started))
		return protocol.NodeInfo{}, err
	}
	b.upsertCachedDirSnapshot(dstParentNodeID, entry)
	b.diag.renameFinalize.observe(time.Since(started))
	return entry, nil
}

func (b *metadataBackend) refreshRenamedNode(relPath, resolvedDestination string, parentID uint64) (protocol.NodeInfo, error) {
	// Rename has just resolved and used the destination. Query its attributes
	// without opening the contents. Re-evaluate any unexpected link normally.
	generation := b.cacheGeneration.Load()
	info, err := os.Lstat(resolvedDestination)
	if err == nil && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return b.recordNodeInfo(relPath, parentID, info, generation), nil
	}
	return b.refreshNodeInfo(relPath, parentID)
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
		return b.withResolvedParent(info, relPath, parentHint), nil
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
	b.mu.Lock()
	if b.cacheGeneration.Load() == generation {
		b.dirSnapshots[nodeID] = dirSnapshotEntry{entries: items, expiresAt: b.now().Add(b.cacheTTL), shared: true}
	}
	b.mu.Unlock()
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
	return b.recordNodeInfo(relPath, parentHint, info, generation), nil
}

func (b *metadataBackend) recordNodeInfo(relPath string, parentHint uint64, info os.FileInfo, generation uint64) protocol.NodeInfo {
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
	entry := nodeInfoFromStat(nodeID, parentID, info)
	b.mu.Lock()
	if b.cacheGeneration.Load() == generation {
		b.attrCache[relPath] = attrCacheEntry{info: entry, expiresAt: b.now().Add(b.cacheTTL)}
	}
	b.mu.Unlock()
	return entry
}

func nodeInfoFromStat(nodeID, parentID uint64, info os.FileInfo) protocol.NodeInfo {
	fileType := protocol.FileTypeFile
	if info.IsDir() {
		fileType = protocol.FileTypeDirectory
	}
	return protocol.NodeInfo{
		NodeID:       nodeID,
		ParentNodeID: parentID,
		Name:         info.Name(),
		FileType:     fileType,
		Size:         info.Size(),
		Mode:         uint32(info.Mode()),
		ModTime:      protocol.NowRFC3339(info.ModTime()),
	}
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
	b.mu.Lock()
	defer b.mu.Unlock()
	snapshot, ok := b.dirSnapshots[nodeID]
	if !ok || !b.isFresh(snapshot.expiresAt) {
		delete(b.dirSnapshots, nodeID)
		return nil, false
	}
	if !snapshot.shared {
		snapshot.shared = true
		b.dirSnapshots[nodeID] = snapshot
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

// Startup happens before the first handshake. Avoid reading the contents of
// an entire workspace just because the files have cacheable extensions.
const (
	maxRootPrefetchFiles = 32
	maxSmallFileEntries  = 256 // at most 64 MiB with the 256 KiB file limit
)

func (b *metadataBackend) prefetchRoot() error {
	b.stats.rootPrefetches.Add(1)
	entries, err := b.refreshDirSnapshot(b.RootNodeID())
	if err != nil {
		return err
	}
	jobs := []prefetchJob{{priority: prefetchPriorityNormal, kind: prefetchJobDirSnapshot, nodeID: b.RootNodeID(), relPath: ""}}
	files := 0
	for _, entry := range entries {
		if b.profile.IsHotDir(entry.Name) && entry.FileType == protocol.FileTypeDirectory {
			b.stats.hotDirPrefetches.Add(1)
			jobs = append(jobs, prefetchJob{priority: prefetchPriorityHigh, kind: prefetchJobDirSnapshot, nodeID: entry.NodeID, relPath: entry.Name})
		}
		if files >= maxRootPrefetchFiles || (len(entries) > maxRootPrefetchFiles && !b.profile.IsHotFile(entry.Name)) {
			continue
		}
		if b.profile.IsSmallFileCandidate(entry.Name, protocol.NodeInfo{FileType: entry.FileType, Size: entry.Size, Name: entry.Name}) {
			files++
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
	if b.profile.IsHotFile(info.Name) && b.profile.IsSmallFileCandidate(relPath, info) {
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

func (b *metadataBackend) loadSmallFileCache(relPath string) (smallFileCacheEntry, bool, error) {
	generation := b.cacheGeneration.Load()
	if entry, ok := b.cachedSmallFile(relPath); ok {
		return entry, true, nil
	}
	var empty smallFileCacheEntry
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
			return empty, false, err
		}
	}
	if !b.profile.IsSmallFileCandidate(relPath, info) {
		return empty, false, nil
	}
	abs, err := b.secureAbsPath(relPath, false)
	if err != nil {
		return empty, false, err
	}
	f, err := openFileShared(abs, os.O_RDONLY, 0)
	if err != nil {
		return empty, false, err
	}
	defer f.Close()
	return b.cacheOpenFile(relPath, f, generation)
}

func (b *metadataBackend) cacheOpenFile(relPath string, f *os.File, generation uint64) (smallFileCacheEntry, bool, error) {
	var empty smallFileCacheEntry
	identity, err := f.Stat()
	if err != nil || !identity.Mode().IsRegular() || identity.Size() > b.profile.SmallFileThreshold {
		return empty, false, err
	}
	data := make([]byte, identity.Size())
	if _, err := f.ReadAt(data, 0); err != nil {
		return empty, false, err
	}
	entry := smallFileCacheEntry{identity: identity, data: data, expiresAt: b.now().Add(b.cacheTTL)}
	b.mu.Lock()
	if b.cacheGeneration.Load() == generation {
		if _, exists := b.smallFileCache[relPath]; !exists && len(b.smallFileCache) >= maxSmallFileEntries {
			// Prefer an expired entry and keep work bounded even under churn.
			victim := ""
			now := b.now()
			for path, cached := range b.smallFileCache {
				victim = path
				if !cached.expiresAt.After(now) {
					break
				}
			}
			delete(b.smallFileCache, victim)
		}
		b.smallFileCache[relPath] = entry
	}
	b.mu.Unlock()
	b.stats.smallFilePrefetches.Add(1)
	return entry, true, nil
}

// Cache entries are immutable. Only copy the requested range at the API boundary.
func (b *metadataBackend) cachedSmallFile(relPath string) (smallFileCacheEntry, bool) {
	b.mu.RLock()
	entry, ok := b.smallFileCache[relPath]
	b.mu.RUnlock()
	return entry, ok && b.isFresh(entry.expiresAt)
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

func (b *metadataBackend) movePathMapping(srcRel, dstRel string, dstParentID uint64, isDir bool) {
	if srcRel == dstRel {
		return
	}
	b.mu.Lock()
	b.cacheGeneration.Add(1)
	srcPrefix := srcRel + string(filepath.Separator)
	dstPrefix := dstRel + string(filepath.Separator)
	if isDir {
		b.moveSubtreeLocked(srcRel, dstRel, srcPrefix, dstPrefix, dstParentID)
	} else {
		// An ordinary file cannot have descendants. Its two keys suffice.
		if replaced, ok := b.nodesByPath[dstRel]; ok {
			delete(b.nodesByID, replaced)
			delete(b.nodesByPath, dstRel)
		}
		if id, ok := b.nodesByPath[srcRel]; ok {
			delete(b.nodesByPath, srcRel)
			b.nodesByPath[dstRel] = id
			b.nodesByID[id] = nodeRecord{id: id, parentID: dstParentID, relPath: dstRel}
		}
		for _, path := range []string{srcRel, dstRel} {
			delete(b.attrCache, path)
			delete(b.negativeCache, path)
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
		if h.pathDetached {
			h.mu.Unlock()
			continue
		}
		if h.relPath == srcRel || (isDir && strings.HasPrefix(h.relPath, srcPrefix)) {
			h.relPath = dstRel + strings.TrimPrefix(h.relPath, srcRel)
			if h.relPath == dstRel {
				h.parentID = dstParentID
			}
		} else if h.relPath == dstRel || (isDir && strings.HasPrefix(h.relPath, dstPrefix)) {
			h.pathDetached = true
		}
		h.mu.Unlock()
	}
}

func (b *metadataBackend) moveSubtreeLocked(srcRel, dstRel, srcPrefix, dstPrefix string, dstParentID uint64) {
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

// Clone once after publishing a snapshot. A burst of edits before the next
// directory read can then reuse the private backing array under b.mu.
func (snapshot *dirSnapshotEntry) prepareWrite(extra int) {
	if snapshot.shared {
		entries := make([]protocol.DirEntry, len(snapshot.entries), len(snapshot.entries)+extra)
		copy(entries, snapshot.entries)
		snapshot.entries = entries
		snapshot.shared = false
	}
}

func (b *metadataBackend) upsertCachedDirSnapshot(parentID uint64, info protocol.NodeInfo) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.upsertCachedDirSnapshotLocked(parentID, info)
}

func (b *metadataBackend) upsertCachedDirSnapshotLocked(parentID uint64, info protocol.NodeInfo) {
	started := time.Now()
	defer func() { b.diag.dirPatch.observe(time.Since(started)) }()
	if parentID == 0 {
		return
	}
	entry := dirEntryFromNodeInfo(info)
	snapshot, ok := b.dirSnapshots[parentID]
	if !ok || !b.isFresh(snapshot.expiresAt) {
		return
	}
	idx := sort.Search(len(snapshot.entries), func(i int) bool { return snapshot.entries[i].Name >= entry.Name })
	if idx < len(snapshot.entries) && snapshot.entries[idx].Name == entry.Name {
		snapshot.prepareWrite(0)
		snapshot.entries[idx] = entry
	} else {
		snapshot.prepareWrite(1)
		snapshot.entries = slices.Insert(snapshot.entries, idx, entry)
	}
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
	snapshot.prepareWrite(0)
	snapshot.entries = slices.Delete(snapshot.entries, idx, idx+1)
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
	b.cacheGeneration.Add(1)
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
	PathDetached  bool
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
		PathDetached:  h.pathDetached,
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
	var walk func(currentRel, prefix string, currentNodeID uint64) error
	walk = func(currentRel, prefix string, currentNodeID uint64) error {
		currentAbs, err := b.secureAbsPath(currentRel, false)
		if err != nil {
			return err
		}
		dirEntries, err := os.ReadDir(currentAbs)
		if err != nil {
			return err
		}
		for _, dirEntry := range dirEntries {
			if dirEntry.Type()&os.ModeSymlink != 0 || dirEntry.IsDir() && b.IsIgnoredDir(dirEntry.Name()) {
				continue
			}
			if len(entries) >= maxSnapshotEntries {
				return fmt.Errorf("snapshot exceeds %d entries", maxSnapshotEntries)
			}
			info, err := dirEntry.Info()
			if os.IsNotExist(err) {
				continue // a concurrent removal is replayed from the journal
			}
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			childRel := filepath.Join(currentRel, dirEntry.Name())
			childInfo := nodeInfoFromStat(b.ensureNode(childRel, currentNodeID), currentNodeID, info)
			relToRoot := prefix + dirEntry.Name()
			entries = append(entries, protocol.SnapshotEntry{RelativePath: relToRoot, Entry: childInfo})
			if recursive && dirEntry.IsDir() {
				if err := walk(childRel, relToRoot+"/", childInfo.NodeID); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(rec.relPath, "", nodeID); err != nil {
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
			if recoveredHandle.nodeID != nodeID || recoveredHandle.writable != writable {
				return 0, 0, errInvalidHandle
			}
			if !recoveredHandle.closed {
				if deleteOnClose {
					recoveredHandle.deleteOnClose = true
				}
				return recoveredHandle.id, recoveredHandle.size, nil
			}
		}
	}
	if previousHandleID != 0 {
		// Re-key a live OS handle. Closing and reopening by name here would
		// fire delete-on-close or switch to a file that replaced the original.
		h, err := b.handleForSession(sessionID, previousHandleID)
		if err == nil {
			h.mu.Lock()
			defer h.mu.Unlock()
			b.mu.Lock()
			defer b.mu.Unlock()
			if h.closed || b.handles[previousHandleID] != h || h.nodeID != nodeID || h.writable != writable {
				return 0, 0, errInvalidHandle
			}
			delete(b.handles, previousHandleID)
			delete(b.recoveredHandles, recoveredHandleKey{sessionID, h.recoveredFrom})
			h.id = b.nextHandleID.Add(1)
			h.recoveredFrom = previousHandleID
			h.deleteOnClose = h.deleteOnClose || deleteOnClose
			b.handles[h.id] = h
			b.recoveredHandles[key] = h.id
			return h.id, h.size, nil
		}
		if !errors.Is(err, errInvalidHandle) {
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
		h := b.handles[handleID]
		if h == nil {
			b.mu.Unlock()
			return 0, 0, errInvalidHandle
		}
		h.recoveredFrom = previousHandleID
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
	return b.revalidateRecord(rec, nil, b.cacheGeneration.Load())
}
