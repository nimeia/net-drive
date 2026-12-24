package mountcore

import (
	"fmt"
	"strings"
	"time"

	platformwindows "developer-mount/internal/platform/windows"
	"developer-mount/internal/protocol"
)

type openDirectory struct {
	DirectoryHandle
	generation uint64
	expiresAt  time.Time
	resume     *directoryResume
}

// The cursor is a server-side snapshot. Retain only the unconsumed part
// of one page so a small caller buffer does not restart the enumeration.
type directoryResume struct {
	generation uint64
	marker     string
	cookie     uint64
	page       DirectoryPage
}

func (m *Mount) directoryPage(h openDirectory, resp protocol.ReadDirResp) DirectoryPage {
	entries := make([]FileInfo, len(resp.Entries))
	prefix := strings.TrimSuffix(h.Path, "/") + "/"
	for i, entry := range resp.Entries {
		name := entry.Name
		path := prefix + name
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
			path = platformwindows.JoinMountPath(h.Path, name)
		}
		info := FileInfo{Path: path, ParentNodeID: h.Info.NodeID, NodeID: entry.NodeID, Name: name,
			IsDirectory: entry.FileType == protocol.FileTypeDirectory, Size: entry.Size, Mode: entry.Mode, ModTime: entry.ModTime}
		entries[i] = m.overlayFileInfo(info)
	}
	// Do not let an old snapshot restore metadata invalidated by a write,
	// watch event or recovery. Reading another page never extends its TTL.
	m.mu.Lock()
	if now := time.Now(); h.generation == m.cacheGeneration && now.Before(h.expiresAt) {
		for i, entry := range resp.Entries {
			if !h.expiresAt.After(m.evictedExpiry) {
				break
			}
			path := entries[i].Path
			key := m.cacheKey(path)
			if existing, ok := m.pathCache[key]; ok && !existing.expiresAt.Before(h.expiresAt) {
				continue
			}
			node := protocol.NodeInfo{NodeID: entry.NodeID, ParentNodeID: h.Info.NodeID, Name: entry.Name,
				FileType: entry.FileType, Size: entry.Size, Mode: entry.Mode, ModTime: entry.ModTime}
			m.storeCachedPathLocked(key, cachedPath{path: path, entry: node, expiresAt: h.expiresAt}, now)
		}
	}
	m.mu.Unlock()
	return DirectoryPage{Entries: entries, NextCookie: resp.NextCookie, EOF: resp.EOF}
}

// ReadDirectoryAfter visits entries after marker in the server's name order.
// If emit declines an entry it will be offered again on the next call with
// the last accepted marker. The returned bool reports end of directory.
func (m *Mount) ReadDirectoryAfter(handleID uint64, marker string, emit func(FileInfo) bool) (bool, error) {
	return m.visitDirectory(handleID, marker, 0, func(entry FileInfo, _ uint64) bool { return emit(entry) })
}

// ReadDirectoryFrom resumes at a numeric cookie. Each emitted entry includes
// the next cookie, excluding the two synthetic FUSE directory entries.
func (m *Mount) ReadDirectoryFrom(handleID, cookie uint64, emit func(FileInfo, uint64) bool) (bool, error) {
	return m.visitDirectory(handleID, "", cookie, emit)
}

func (m *Mount) visitDirectory(handleID uint64, marker string, cookie uint64, emit func(FileInfo, uint64) bool) (bool, error) {
	m.mu.Lock()
	h, ok := m.directoryHandles[handleID]
	generation := m.cacheGeneration
	page := DirectoryPage{NextCookie: cookie}
	seek := marker
	if prev := h.resume; prev != nil {
		matches := (marker != "" && prev.marker == marker) || (marker == "" && prev.cookie == cookie)
		if matches && prev.generation == generation {
			page, cookie = prev.page, prev.cookie
			seek = ""
		}
		h.resume = nil
		m.directoryHandles[handleID] = h
	}
	m.mu.Unlock()
	if !ok {
		return false, ErrInvalidHandle
	}
	save := func(rest DirectoryPage) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if current, exists := m.directoryHandles[handleID]; exists && generation == m.cacheGeneration {
			current.resume = &directoryResume{generation: generation, marker: marker, cookie: cookie, page: rest}
			m.directoryHandles[handleID] = current
		}
	}
	for {
		for i, entry := range page.Entries {
			// An arbitrary seek or a recovered cursor starts at the first
			// page. The server orders by original names, not folded names.
			if entry.Name <= seek {
				cookie++
				continue
			}
			if !emit(entry, cookie+1) {
				page.Entries = page.Entries[i:]
				save(page)
				return false, nil
			}
			marker = entry.Name
			cookie++
		}
		if page.EOF {
			// A full caller buffer may require a final read just to report EOF.
			save(DirectoryPage{EOF: true})
			return true, nil
		}
		cookie = page.NextCookie
		resp, err := m.client.ReadDir(h.RemoteCursorID, cookie, 256)
		if err != nil {
			return false, err
		}
		if !resp.EOF && resp.NextCookie <= cookie {
			return false, fmt.Errorf("directory cursor did not advance")
		}
		page = m.directoryPage(h, resp)
	}
}
