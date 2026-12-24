package mountcore

import (
	"strings"
	"time"
)

const (
	gitHotCacheTTL    = 30 * time.Second
	gitSmallFileLimit = 256 * 1024
)

type cachedSmallFile struct {
	data      []byte
	size      int64
	modTime   string
	expiresAt time.Time
}

func isGitHotPath(path string) bool {
	lower := strings.ToLower(path)
	return lower == "/.git" || strings.HasPrefix(lower, "/.git/")
}

func gitPathCacheTTL(path string, base time.Duration) time.Duration {
	if isGitHotPath(path) {
		return gitHotCacheTTL
	}
	return base
}

func (m *Mount) readGitSmallFile(path string, offset int64, length uint32) (ReadResult, bool) {
	key := m.cacheKey(path)
	now := time.Now()
	m.mu.RLock()
	cached, ok := m.smallFiles[key]
	m.mu.RUnlock()
	if !ok || !now.Before(cached.expiresAt) {
		return ReadResult{}, false
	}
	if offset < 0 {
		return ReadResult{}, false
	}
	if offset >= cached.size {
		return ReadResult{Offset: offset, EOF: true}, true
	}
	end := offset + int64(length)
	if end > cached.size {
		end = cached.size
	}
	return ReadResult{Data: cached.data[offset:end], Offset: offset, EOF: end >= cached.size}, true
}

func (m *Mount) rememberGitSmallFile(path string, info FileInfo, data []byte) {
	if !isGitHotPath(path) || info.Size > gitSmallFileLimit || int64(len(data)) != info.Size {
		return
	}
	copied := append([]byte(nil), data...)
	m.mu.Lock()
	if m.smallFiles == nil {
		m.smallFiles = map[string]cachedSmallFile{}
	}
	m.smallFiles[m.cacheKey(path)] = cachedSmallFile{
		data:      copied,
		size:      info.Size,
		modTime:   info.ModTime,
		expiresAt: time.Now().Add(gitHotCacheTTL),
	}
	m.mu.Unlock()
}

func (m *Mount) dropGitSmallFilesLocked(paths map[string]struct{}) {
	if len(m.smallFiles) == 0 {
		return
	}
	if _, root := paths["/"]; root {
		m.smallFiles = map[string]cachedSmallFile{}
		return
	}
	for key := range m.smallFiles {
		path := key
		for path != "" {
			if _, match := paths[path]; match {
				delete(m.smallFiles, key)
				break
			}
			idx := strings.LastIndexByte(path, '/')
			if idx <= 0 {
				break
			}
			path = path[:idx]
		}
	}
}
