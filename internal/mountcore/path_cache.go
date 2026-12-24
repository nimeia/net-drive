package mountcore

import (
	"strings"
	"time"

	"developer-mount/internal/protocol"
)

// The synthetic root is permanent and has no slot. Open handles and cursors
// have their own lifetimes and do not pin entries in this cache.
const maxCachedPaths = 16 * 1024

type cachedPath struct {
	path      string
	entry     protocol.NodeInfo
	expiresAt time.Time
	slot      int
}

func (c cachedPath) expired(now time.Time) bool {
	return c.path != "/" && !now.Before(c.expiresAt)
}

func (m *Mount) cachePathLocked(path string, entry protocol.NodeInfo) {
	now := time.Now()
	m.storeCachedPathLocked(m.cacheKey(path), cachedPath{path: path, entry: entry, expiresAt: now.Add(gitPathCacheTTL(path, m.opts.PathCacheTTL))}, now)
}

// Rotate over a dense slice of keys so inserts can reclaim expired paths
// without scanning the map or running a timer per mount. Hits remain read-only.
func (m *Mount) storeCachedPathLocked(key string, item cachedPath, now time.Time) {
	var oldKey string
	var old cachedPath
	for range 4 {
		if len(m.cacheKeys) == 0 {
			break
		}
		// Walk backwards so a stream of appends cannot keep the scan
		// following the newest entry forever.
		if m.cacheNext == 0 || m.cacheNext > len(m.cacheKeys) {
			m.cacheNext = len(m.cacheKeys)
		}
		m.cacheNext--
		oldKey = m.cacheKeys[m.cacheNext]
		old = m.pathCache[oldKey]
		if now.Before(old.expiresAt) {
			break
		}
		m.removeCachedPathLocked(oldKey, old)
	}
	if prev, exists := m.pathCache[key]; exists {
		item.slot = prev.slot
	} else if len(m.cacheKeys) < maxCachedPaths {
		item.slot = len(m.cacheKeys)
		m.cacheKeys = append(m.cacheKeys, key)
	} else {
		// The last slot inspected was live. Remember how new its metadata
		// was so an older directory snapshot cannot restore it after eviction.
		item.slot = old.slot
		if old.expiresAt.After(m.evictedExpiry) {
			m.evictedExpiry = old.expiresAt
		}
		delete(m.pathCache, oldKey)
		m.cacheKeys[item.slot] = key
	}
	m.pathCache[key] = item
}

func (m *Mount) removeCachedPathLocked(key string, item cachedPath) {
	last := len(m.cacheKeys) - 1
	if item.slot != last {
		movedKey := m.cacheKeys[last]
		moved := m.pathCache[movedKey]
		moved.slot = item.slot
		m.pathCache[movedKey] = moved
		m.cacheKeys[item.slot] = movedKey
	}
	m.cacheKeys[last] = ""
	m.cacheKeys = m.cacheKeys[:last]
	delete(m.pathCache, key)
}

func (m *Mount) revalidatePathsLocked(nodes map[uint64]*protocol.RevalidateEntry) {
	if len(nodes) == 0 {
		m.invalidateAllLocked()
		return
	}
	m.cacheGeneration++
	now := time.Now()
	expiry := now.Add(m.opts.PathCacheTTL)
	for path, cached := range m.pathCache {
		if cached.expired(now) {
			m.removeCachedPathLocked(path, cached)
			continue
		}
		// A directory can expire or be evicted before its children.
		// Revalidating a child alone cannot detect an ancestor rename.
		if cut := strings.LastIndexByte(path, '/'); cut > 0 {
			dir, ok := m.pathCache[path[:cut]]
			if !ok || dir.expired(now) || dir.entry.NodeID != cached.entry.ParentNodeID {
				m.invalidateAllLocked()
				return
			}
		}
		result, ok := nodes[cached.entry.NodeID]
		if !ok || !result.Exists || result.Error != "" ||
			(path != "/" && (result.Entry.Name != cached.entry.Name || result.Entry.ParentNodeID != cached.entry.ParentNodeID)) {
			if path == "/" {
				// Use the synthetic root until a fresh GetAttr succeeds.
				cached.expiresAt = time.Time{}
				m.pathCache[path] = cached
				continue
			}
			if cached.entry.FileType == protocol.FileTypeDirectory {
				m.invalidateAllLocked()
				return
			}
			m.removeCachedPathLocked(path, cached)
			continue
		}
		cached.entry = result.Entry
		cached.expiresAt = expiry
		m.pathCache[path] = cached
	}
}
