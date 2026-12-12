package server

import (
	"os"
	"path/filepath"

	"developer-mount/internal/protocol"
)

// Reconnects commonly validate a whole directory page. On Windows the
// directory listing already includes the attributes for each regular entry.
// Keep the request's ordering, including duplicates and unknown node IDs.
func (b *metadataBackend) revalidateNodes(ids []uint64) []protocol.RevalidateEntry {
	const groupThreshold = 16
	records := make([]nodeRecord, len(ids))
	generation := b.cacheGeneration.Load()
	b.mu.RLock()
	for i, id := range ids {
		records[i] = b.nodesByID[id]
	}
	b.mu.RUnlock()
	infos := make([]os.FileInfo, len(ids))
	if len(ids) >= groupThreshold {
		groups := make(map[string][]int)
		for i, rec := range records {
			if rec.relPath == "" {
				continue
			}
			parent := filepath.Dir(rec.relPath)
			groups[parent] = append(groups[parent], i)
		}
		for dir, indices := range groups {
			if len(indices) >= groupThreshold {
				b.readSiblingInfo(dir, indices, records, infos)
			}
		}
	}

	results := make([]protocol.RevalidateEntry, len(ids))
	for i, rec := range records {
		if rec.id == 0 {
			results[i].NodeID = ids[i]
			continue
		}
		entry, err := b.revalidateRecord(rec, infos[i], generation)
		if err != nil {
			entry.Error = string(protocolErrorCodeForBackend(err))
		}
		results[i] = entry
	}
	return results
}

func (b *metadataBackend) readSiblingInfo(parent string, indices []int, records []nodeRecord, infos []os.FileInfo) {
	abs, err := b.secureAbsPath(parent, false)
	if err != nil {
		return
	}
	dir, err := os.Open(abs)
	if err != nil {
		return
	}
	defer dir.Close()
	wanted := make(map[string][]int, len(indices))
	for _, i := range indices {
		name := filepath.Base(records[i].relPath)
		wanted[name] = append(wanted[name], i)
	}
	// A sparse selection from a very large directory should not scan it
	// in full. Resolve unmatched names and reparse points individually.
	for budget := max(512, 8*len(indices)); budget > 0 && len(wanted) > 0; {
		batch, err := dir.ReadDir(min(256, budget))
		for _, item := range batch {
			positions := wanted[item.Name()]
			if len(positions) == 0 {
				continue
			}
			delete(wanted, item.Name())
			info, statErr := item.Info()
			if statErr != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				continue
			}
			for _, i := range positions {
				infos[i] = info
			}
		}
		if err != nil || len(batch) == 0 {
			break
		}
		budget -= len(batch)
	}
}

func (b *metadataBackend) revalidateRecord(rec nodeRecord, info os.FileInfo, generation uint64) (protocol.RevalidateEntry, error) {
	result := protocol.RevalidateEntry{NodeID: rec.id}
	if info == nil {
		// Revalidation must bypass cached positive and negative lookups.
		abs, err := b.secureAbsPath(rec.relPath, false)
		if err == nil {
			info, err = os.Stat(abs)
		}
		if err != nil && !os.IsNotExist(err) {
			return result, err
		}
	}
	var entry protocol.NodeInfo
	if info != nil {
		entry = nodeInfoFromStat(rec.id, rec.parentID, info)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.nodesByID[rec.id] != rec || b.nodesByPath[rec.relPath] != rec.id {
		return result, nil
	}
	if info == nil {
		if rec.relPath != "" && generation == b.cacheGeneration.Load() {
			delete(b.nodesByPath, rec.relPath)
			delete(b.nodesByID, rec.id)
			delete(b.attrCache, rec.relPath)
			delete(b.smallFileCache, rec.relPath)
			delete(b.dirSnapshots, rec.parentID)
			delete(b.dirSnapshots, rec.id)
		}
		return result, nil
	}
	if generation == b.cacheGeneration.Load() {
		delete(b.negativeCache, rec.relPath)
		delete(b.smallFileCache, rec.relPath)
		b.attrCache[rec.relPath] = attrCacheEntry{info: entry, expiresAt: b.now().Add(b.cacheTTL)}
	}
	result.Exists = true
	result.Entry = entry
	return result, nil
}
