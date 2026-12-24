package mountcore

import "developer-mount/internal/protocol"

// WinFsp/cgofuse notify action bits. Kept here so tests and the host agree
// without importing fuse from mountcore.
const (
	NotifyMkdir    uint32 = 0x0001
	NotifyRmdir    uint32 = 0x0002
	NotifyCreate   uint32 = 0x0004
	NotifyUnlink   uint32 = 0x0008
	NotifyChmod    uint32 = 0x0010
	NotifyTruncate uint32 = 0x0100
)

func notifyActionFor(eventType protocol.EventType) uint32 {
	switch eventType {
	case protocol.EventCreate:
		return NotifyCreate | NotifyMkdir
	case protocol.EventDelete:
		return NotifyUnlink | NotifyRmdir
	case protocol.EventRenameFrom:
		return NotifyUnlink | NotifyRmdir
	case protocol.EventRenameTo:
		return NotifyCreate | NotifyMkdir
	case protocol.EventContentChanged:
		return NotifyTruncate
	case protocol.EventMetaChanged:
		return NotifyChmod
	default:
		return NotifyCreate | NotifyUnlink | NotifyTruncate
	}
}

func (m *Mount) SetNotify(fn func(path string, action uint32)) {
	m.mu.Lock()
	m.notifyFn = fn
	m.mu.Unlock()
}

func (m *Mount) emitNotify(path string, action uint32) {
	if path == "" || action == 0 {
		return
	}
	m.mu.RLock()
	fn := m.notifyFn
	m.mu.RUnlock()
	if fn != nil {
		fn(path, action)
	}
}

func (m *Mount) notifyEvents(events []protocol.WatchEvent) {
	for _, event := range events {
		action := notifyActionFor(event.EventType)
		if event.Path != "" {
			m.emitNotify(event.Path, action)
		}
		if event.OldPath != "" && event.OldPath != event.Path {
			m.emitNotify(event.OldPath, action)
		}
	}
}
