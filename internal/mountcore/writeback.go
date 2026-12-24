package mountcore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"developer-mount/internal/protocol"
)

const (
	WritebackDirty     = "dirty"
	WritebackPending   = "pending"
	WritebackUploading = "uploading"
	WritebackFailed    = "failed"
	WritebackConflict  = "conflict"
	WritebackPinned    = "pinned"
)

const (
	writebackStatusFile   = "status.json"
	writebackManifestFile = "manifest.json"
	writebackDataDir      = "data"
	writebackReadChunk    = 64 * 1024
)

// WritebackSnapshot is the activity/diagnostics view of one cached write.
type WritebackSnapshot struct {
	Path       string `json:"path"`
	NodeID     uint64 `json:"node_id,omitempty"`
	State      string `json:"state"`
	Size       int64  `json:"size"`
	Error      string `json:"error,omitempty"`
	Generation string `json:"generation,omitempty"`
}

type writebackStatusFileContents struct {
	Entries []WritebackSnapshot `json:"entries"`
}

type writebackManifest struct {
	Records []writebackRecord `json:"records"`
}

type writebackRecord struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	NodeID   uint64 `json:"node_id"`
	ParentID uint64 `json:"parent_id"`
	Name     string `json:"name"`
	Baseline string `json:"baseline"`
	State    string `json:"state"`
	Size     int64  `json:"size"`
	ModTime  string `json:"mod_time,omitempty"`
	Error    string `json:"error,omitempty"`
	Seq      uint64 `json:"seq"`
	Dirty    bool   `json:"dirty"`
}

type writebackEntry struct {
	rec  writebackRecord
	file *os.File
}

type writebackStore struct {
	dir            string
	client         ProtocolClient
	logf           func(string)
	keyFn          func(string) string
	dataDir        string
	bytesPerSecond int64

	mu      sync.Mutex
	records map[string]*writebackEntry
	stopped bool
	kick    chan struct{}
	stop    chan struct{}
	done    chan struct{}
	nextSeq uint64
}

func DefaultWritebackDir() string {
	root, err := os.UserCacheDir()
	if err != nil || root == "" {
		return filepath.Join(os.TempDir(), "DeveloperMount", "writeback")
	}
	return filepath.Join(root, "DeveloperMount", "writeback")
}

func WritebackDirFor(address, workspace, drive string) string {
	key := address + "|" + workspace + "|" + drive
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(DefaultWritebackDir(), hex.EncodeToString(sum[:8]))
}

func ReadWritebackStatus(dir string) []WritebackSnapshot {
	if dir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, writebackStatusFile))
	if err != nil {
		return nil
	}
	var file writebackStatusFileContents
	if json.Unmarshal(data, &file) != nil {
		return nil
	}
	return file.Entries
}

func generationOf(nodeID uint64, size int64, modTime string) string {
	return fmt.Sprintf("%d:%d:%s", nodeID, size, modTime)
}

func generationFromNode(node protocol.NodeInfo) string {
	return generationOf(node.NodeID, node.Size, node.ModTime)
}

func generationFromInfo(info FileInfo) string {
	return generationOf(info.NodeID, info.Size, info.ModTime)
}

func cacheFileID(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:8])
}

func newWritebackStore(dir string, client ProtocolClient, caseSensitive bool, logf func(string), bytesPerSecond int64) (*writebackStore, error) {
	if dir == "" {
		return nil, fmt.Errorf("writeback directory is empty")
	}
	dataDir := filepath.Join(dir, writebackDataDir)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	s := &writebackStore{
		dir:            dir,
		client:         client,
		logf:           logf,
		dataDir:        dataDir,
		bytesPerSecond: bytesPerSecond,
		records:        map[string]*writebackEntry{},
		kick:           make(chan struct{}, 1),
		stop:           make(chan struct{}),
		done:           make(chan struct{}),
	}
	if caseSensitive {
		s.keyFn = func(p string) string { return p }
	} else {
		s.keyFn = strings.ToLower
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	go s.loop()
	return s, nil
}

func (s *writebackStore) key(p string) string {
	if s.keyFn != nil {
		return s.keyFn(p)
	}
	return p
}

func (s *writebackStore) log(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if s.logf != nil {
		s.logf(msg)
		return
	}
	log.Print(msg)
}

func (s *writebackStore) dataPath(id string) string {
	return filepath.Join(s.dataDir, id+".bin")
}

func (s *writebackStore) load() error {
	data, err := os.ReadFile(filepath.Join(s.dir, writebackManifestFile))
	if err != nil {
		if os.IsNotExist(err) {
			return s.writeStatusLocked()
		}
		return err
	}
	var manifest writebackManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	for i := range manifest.Records {
		rec := manifest.Records[i]
		if rec.ID == "" || rec.Path == "" {
			continue
		}
		if rec.State == WritebackUploading {
			rec.State = WritebackPending
			rec.Error = ""
		}
		if rec.State == WritebackDirty {
			rec.State = WritebackPending
		}
		file, err := os.OpenFile(s.dataPath(rec.ID), os.O_RDWR, 0o600)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if info, statErr := file.Stat(); statErr == nil {
			rec.Size = info.Size()
		}
		if rec.Seq > s.nextSeq {
			s.nextSeq = rec.Seq
		}
		s.records[s.key(rec.Path)] = &writebackEntry{rec: rec, file: file}
	}
	return s.persistLocked()
}

func (s *writebackStore) loop() {
	defer close(s.done)
	for {
		select {
		case <-s.stop:
			s.uploadAll()
			return
		case <-s.kick:
			s.uploadAll()
		}
	}
}

func (s *writebackStore) Kick() {
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()
	if stopped {
		return
	}
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *writebackStore) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	for _, entry := range s.records {
		if entry.rec.Dirty && (entry.rec.State == WritebackDirty || entry.rec.State == "") {
			entry.rec.State = WritebackPending
		}
		if entry.file != nil {
			_ = entry.file.Sync()
		}
	}
	_ = s.persistLocked()
	close(s.stop)
	s.mu.Unlock()
	<-s.done
	s.mu.Lock()
	s.closeFilesLocked()
	_ = s.persistLocked()
	s.mu.Unlock()
}

func (s *writebackStore) closeFilesLocked() {
	for _, entry := range s.records {
		if entry.file != nil {
			_ = entry.file.Close()
			entry.file = nil
		}
	}
}

func (s *writebackStore) has(path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.records[s.key(path)]
	return ok
}

func (s *writebackStore) localInfo(path string) (FileInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.records[s.key(path)]
	if !ok {
		return FileInfo{}, false
	}
	return FileInfo{
		Path:         entry.rec.Path,
		NodeID:       entry.rec.NodeID,
		ParentNodeID: entry.rec.ParentID,
		Name:         entry.rec.Name,
		Size:         entry.rec.Size,
		ModTime:      entry.rec.ModTime,
	}, true
}

func (s *writebackStore) pin(info FileInfo, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := s.key(info.Path)
	if _, ok := s.records[key]; ok {
		return nil
	}
	id := cacheFileID(info.Path)
	file, err := os.OpenFile(s.dataPath(id), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if len(data) > 0 {
		if _, err := file.Write(data); err != nil {
			_ = file.Close()
			_ = os.Remove(s.dataPath(id))
			return err
		}
	}
	s.nextSeq++
	s.records[key] = &writebackEntry{
		rec: writebackRecord{
			ID:       id,
			Path:     info.Path,
			NodeID:   info.NodeID,
			ParentID: info.ParentNodeID,
			Name:     info.Name,
			Baseline: generationFromInfo(info),
			State:    WritebackPinned,
			Size:     int64(len(data)),
			ModTime:  info.ModTime,
			Seq:      s.nextSeq,
			Dirty:    false,
		},
		file: file,
	}
	return s.persistLocked()
}

func (s *writebackStore) size(path string) (int64, bool) {
	size, _, ok := s.stat(path)
	return size, ok
}

func (s *writebackStore) stat(path string) (int64, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.records[s.key(path)]
	if !ok {
		return 0, "", false
	}
	return entry.rec.Size, entry.rec.ModTime, true
}

func touchNow() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func (entry *writebackEntry) touch() {
	entry.rec.ModTime = touchNow()
}

func (s *writebackStore) snapshot() []WritebackSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked(true)
}

func (s *writebackStore) snapshotLocked(includeDirty bool) []WritebackSnapshot {
	out := make([]WritebackSnapshot, 0, len(s.records))
	for _, entry := range s.records {
		state := entry.rec.State
		if state == WritebackDirty || state == "" {
			if !includeDirty {
				continue
			}
			state = WritebackDirty
		}
		out = append(out, WritebackSnapshot{
			Path:       entry.rec.Path,
			NodeID:     entry.rec.NodeID,
			State:      state,
			Size:       entry.rec.Size,
			Error:      entry.rec.Error,
			Generation: entry.rec.Baseline,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (s *writebackStore) prepare(info FileInfo, data []byte, truncate bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := s.key(info.Path)
	if existing, ok := s.records[key]; ok {
		existing.rec.NodeID = info.NodeID
		existing.rec.ParentID = info.ParentNodeID
		existing.rec.Name = info.Name
		if truncate {
			if err := existing.file.Truncate(0); err != nil {
				return err
			}
			if _, err := existing.file.Seek(0, io.SeekStart); err != nil {
				return err
			}
			existing.rec.Size = 0
			existing.rec.Dirty = true
			existing.touch()
			if existing.rec.State != WritebackConflict {
				existing.rec.State = WritebackDirty
			}
			s.nextSeq++
			existing.rec.Seq = s.nextSeq
		}
		return s.persistLocked()
	}
	id := cacheFileID(info.Path)
	file, err := os.OpenFile(s.dataPath(id), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(s.dataPath(id))
		return err
	}
	s.nextSeq++
	entry := &writebackEntry{
		rec: writebackRecord{
			ID:       id,
			Path:     info.Path,
			NodeID:   info.NodeID,
			ParentID: info.ParentNodeID,
			Name:     info.Name,
			Baseline: generationFromInfo(info),
			State:    WritebackDirty,
			Size:     int64(len(data)),
			ModTime:  info.ModTime,
			Seq:      s.nextSeq,
			Dirty:    truncate,
		},
		file: file,
	}
	if truncate {
		entry.rec.Size = 0
		entry.rec.Dirty = true
		entry.touch()
		if err := file.Truncate(0); err != nil {
			_ = file.Close()
			return err
		}
	}
	s.records[key] = entry
	return s.persistLocked()
}

func (s *writebackStore) Write(path string, offset int64, data []byte) (int, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, err := s.requireLocked(path)
	if err != nil {
		return 0, 0, err
	}
	if offset < 0 {
		return 0, 0, fmt.Errorf("invalid write offset")
	}
	if _, err := entry.file.WriteAt(data, offset); err != nil {
		return 0, 0, err
	}
	end := offset + int64(len(data))
	if end > entry.rec.Size {
		entry.rec.Size = end
	}
	entry.rec.Dirty = true
	entry.touch()
	if entry.rec.State != WritebackConflict {
		entry.rec.State = WritebackDirty
	}
	s.nextSeq++
	entry.rec.Seq = s.nextSeq
	if err := s.persistLocked(); err != nil {
		return 0, 0, err
	}
	return len(data), entry.rec.Size, nil
}

func (s *writebackStore) Truncate(path string, size int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, err := s.requireLocked(path)
	if err != nil {
		return 0, err
	}
	if err := entry.file.Truncate(size); err != nil {
		return 0, err
	}
	entry.rec.Size = size
	entry.rec.Dirty = true
	entry.touch()
	if entry.rec.State != WritebackConflict {
		entry.rec.State = WritebackDirty
	}
	s.nextSeq++
	entry.rec.Seq = s.nextSeq
	if err := s.persistLocked(); err != nil {
		return 0, err
	}
	return size, nil
}

func (s *writebackStore) Read(path string, offset int64, length uint32) (ReadResult, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.records[s.key(path)]
	if !ok {
		return ReadResult{}, false, nil
	}
	if offset < 0 {
		return ReadResult{}, true, fmt.Errorf("invalid read offset")
	}
	if offset >= entry.rec.Size {
		return ReadResult{Offset: offset, EOF: true}, true, nil
	}
	end := offset + int64(length)
	if end > entry.rec.Size {
		end = entry.rec.Size
	}
	buf := make([]byte, end-offset)
	n, err := entry.file.ReadAt(buf, offset)
	if err != nil && err != io.EOF {
		return ReadResult{}, true, err
	}
	buf = buf[:n]
	return ReadResult{Data: buf, Offset: offset, EOF: offset+int64(n) >= entry.rec.Size}, true, nil
}

func (s *writebackStore) Flush(path string) error {
	s.mu.Lock()
	entry, err := s.requireLocked(path)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if err := entry.file.Sync(); err != nil {
		s.mu.Unlock()
		return err
	}
	queued := false
	if entry.rec.Dirty {
		entry.rec.State = WritebackPending
		entry.rec.Dirty = false
		entry.rec.Error = ""
		entry.touch()
		if err := s.persistLocked(); err != nil {
			s.mu.Unlock()
			return err
		}
		s.log("writeback pending path=%s size=%d", entry.rec.Path, entry.rec.Size)
		queued = true
	}
	s.mu.Unlock()
	if queued {
		s.Kick()
	}
	return nil
}

func (s *writebackStore) Complete(path string) error {
	if err := s.Flush(path); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.records[s.key(path)]
	if !ok {
		return nil
	}
	if entry.rec.State == WritebackPinned {
		return s.persistLocked()
	}
	if !entry.rec.Dirty && (entry.rec.State == WritebackDirty || entry.rec.State == "") {
		s.removeLocked(path)
		return s.persistLocked()
	}
	return nil
}

func (s *writebackStore) Discard(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(path)
	_ = s.persistLocked()
}

func (s *writebackStore) Rename(src, dst string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	srcKey := s.key(src)
	dstKey := s.key(dst)
	entry, ok := s.records[srcKey]
	if !ok {
		return
	}
	if dstEntry, exists := s.records[dstKey]; exists && dstEntry != entry {
		s.closeAndRemoveFileLocked(dstEntry)
		delete(s.records, dstKey)
	}
	entry.rec.Path = dst
	entry.rec.Name = path.Base(dst)
	delete(s.records, srcKey)
	s.records[dstKey] = entry
	_ = s.persistLocked()
}

func (s *writebackStore) requireLocked(path string) (*writebackEntry, error) {
	entry, ok := s.records[s.key(path)]
	if !ok {
		return nil, fmt.Errorf("writeback: no cache for %s", path)
	}
	return entry, nil
}

func (s *writebackStore) removeLocked(path string) {
	key := s.key(path)
	entry, ok := s.records[key]
	if !ok {
		return
	}
	s.closeAndRemoveFileLocked(entry)
	delete(s.records, key)
}

func (s *writebackStore) closeAndRemoveFileLocked(entry *writebackEntry) {
	if entry.file != nil {
		_ = entry.file.Close()
		entry.file = nil
	}
	if entry.rec.ID != "" {
		_ = os.Remove(s.dataPath(entry.rec.ID))
	}
}

func (s *writebackStore) persistLocked() error {
	records := make([]writebackRecord, 0, len(s.records))
	for _, entry := range s.records {
		records = append(records, entry.rec)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Path < records[j].Path })
	data, err := json.MarshalIndent(writebackManifest{Records: records}, "", "  ")
	if err != nil {
		return err
	}
	if err := replaceFile(filepath.Join(s.dir, writebackManifestFile), data); err != nil {
		return err
	}
	return s.writeStatusLocked()
}

func (s *writebackStore) writeStatusLocked() error {
	data, err := json.MarshalIndent(writebackStatusFileContents{Entries: s.snapshotLocked(false)}, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(filepath.Join(s.dir, writebackStatusFile), data)
}

func replaceFile(dest string, data []byte) error {
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err == nil {
		return nil
	}
	_ = os.Remove(dest)
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *writebackStore) uploadAll() {
	s.mu.Lock()
	type job struct {
		path string
		seq  uint64
	}
	jobs := make([]job, 0, len(s.records))
	for _, entry := range s.records {
		switch entry.rec.State {
		case WritebackPending, WritebackFailed, WritebackUploading:
			jobs = append(jobs, job{path: entry.rec.Path, seq: entry.rec.Seq})
		}
	}
	s.mu.Unlock()
	for _, job := range jobs {
		s.uploadOne(job.path, job.seq)
	}
}

func (s *writebackStore) uploadOne(path string, seq uint64) {
	s.mu.Lock()
	entry, ok := s.records[s.key(path)]
	if !ok || entry.rec.Seq != seq {
		s.mu.Unlock()
		return
	}
	if entry.rec.State == WritebackConflict {
		s.mu.Unlock()
		return
	}
	entry.rec.State = WritebackUploading
	entry.rec.Error = ""
	rec := entry.rec
	if err := entry.file.Sync(); err != nil {
		s.failLocked(entry, err)
		s.mu.Unlock()
		return
	}
	buf := make([]byte, rec.Size)
	if rec.Size > 0 {
		if _, err := entry.file.ReadAt(buf, 0); err != nil && err != io.EOF {
			s.failLocked(entry, err)
			s.mu.Unlock()
			return
		}
	}
	_ = s.persistLocked()
	s.mu.Unlock()

	s.log("writeback uploading path=%s size=%d", rec.Path, rec.Size)
	s.throttle(len(buf))
	if err := s.pushRemote(rec, buf); err != nil {
		s.mu.Lock()
		current, ok := s.records[s.key(path)]
		if ok && current.rec.Seq == seq {
			if isConflict(err) {
				current.rec.State = WritebackConflict
				current.rec.Error = err.Error()
				s.log("writeback conflict path=%s remote changed since open", rec.Path)
			} else {
				s.failLocked(current, err)
			}
			_ = s.persistLocked()
		}
		s.mu.Unlock()
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.records[s.key(path)]
	if !ok {
		return
	}
	if current.rec.Seq != seq {
		current.rec.State = WritebackPending
		_ = s.persistLocked()
		s.Kick()
		return
	}
	s.log("writeback uploaded path=%s", rec.Path)
	s.removeLocked(path)
	_ = s.persistLocked()
}

var errRemoteConflict = fmt.Errorf("writeback: remote changed since open")

func isConflict(err error) bool {
	return err == errRemoteConflict
}

func (s *writebackStore) failLocked(entry *writebackEntry, err error) {
	entry.rec.State = WritebackFailed
	entry.rec.Error = err.Error()
	s.log("writeback failed path=%s error=%s", entry.rec.Path, err.Error())
}

func (s *writebackStore) throttle(n int) {
	if s.bytesPerSecond <= 0 || n <= 0 {
		return
	}
	wait := time.Duration(int64(n) * int64(time.Second) / s.bytesPerSecond)
	if wait > 0 {
		time.Sleep(wait)
	}
}

func (s *writebackStore) pushRemote(rec writebackRecord, data []byte) error {
	client, ok := s.client.(WritableProtocolClient)
	if !ok {
		return ErrUnsupported
	}
	attr, err := s.client.GetAttr(rec.NodeID)
	if err != nil {
		return err
	}
	if generationFromNode(attr.Entry) != rec.Baseline {
		return errRemoteConflict
	}
	opened, err := client.OpenWrite(rec.NodeID, false)
	if err != nil {
		return err
	}
	closeRemote := func() { _, _ = s.client.CloseHandle(opened.HandleID) }
	if len(data) > 0 {
		if _, err := client.Write(opened.HandleID, 0, data); err != nil {
			closeRemote()
			return err
		}
	}
	if _, err := client.Truncate(opened.HandleID, int64(len(data))); err != nil {
		closeRemote()
		return err
	}
	if _, err := client.Flush(opened.HandleID); err != nil {
		closeRemote()
		return err
	}
	if _, err := s.client.CloseHandle(opened.HandleID); err != nil {
		return err
	}
	return nil
}

func (m *Mount) Stop() {
	if m.writeback != nil {
		m.writeback.Stop()
	}
}

func (m *Mount) KickWriteback() {
	if m.writeback != nil {
		m.writeback.Kick()
	}
}

func (m *Mount) overlayFileInfo(info FileInfo) FileInfo {
	if m.writeback == nil || info.IsDirectory {
		return info
	}
	size, modTime, ok := m.writeback.stat(info.Path)
	if !ok {
		return info
	}
	info.Size = size
	if modTime != "" {
		info.ModTime = modTime
	}
	return info
}

func (m *Mount) prepareWriteback(info FileInfo, truncate bool) error {
	if m.writeback == nil {
		return nil
	}
	if !truncate && m.writeback.has(info.Path) {
		return m.writeback.prepare(info, nil, false)
	}
	var data []byte
	if !truncate {
		var err error
		data, err = m.readRemoteFile(info.NodeID)
		if err != nil {
			return err
		}
		info.Size = int64(len(data))
	}
	return m.writeback.prepare(info, data, truncate)
}

func (m *Mount) readRemoteFile(nodeID uint64) ([]byte, error) {
	resp, err := m.client.OpenRead(nodeID)
	if err != nil {
		return nil, err
	}
	defer func() { _, _ = m.client.CloseHandle(resp.HandleID) }()
	var buf []byte
	var offset int64
	for {
		chunk, err := m.client.Read(resp.HandleID, offset, writebackReadChunk)
		if err != nil {
			return nil, err
		}
		buf = append(buf, chunk.Data...)
		offset += int64(len(chunk.Data))
		if chunk.EOF || len(chunk.Data) == 0 {
			break
		}
	}
	return buf, nil
}

func (m *Mount) pinWritebackBaseline(info FileInfo) FileInfo {
	if m.writeback == nil {
		return info
	}
	resp, err := m.client.GetAttr(info.NodeID)
	if err != nil {
		return info
	}
	pinned := fileInfoFromNode(info.Path, resp.Entry)
	return pinned
}

func (m *Mount) updateHandleSize(handleID uint64, size int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if current, ok := m.fileHandles[handleID]; ok {
		current.Info.Size = size
		m.fileHandles[handleID] = current
		m.rememberWritebackSizeLocked(current.Path, size)
	}
}

func (m *Mount) rememberWritebackSizeLocked(path string, size int64) {
	key := m.cacheKey(path)
	cached, ok := m.pathCache[key]
	if !ok {
		return
	}
	cached.entry.Size = size
	cached.expiresAt = time.Now().Add(m.opts.PathCacheTTL)
	m.pathCache[key] = cached
}
