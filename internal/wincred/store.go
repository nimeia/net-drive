package wincred

import "sync"

// Store holds a single secret. Windows uses Credential Manager; tests inject Memory.
type Store struct {
	Target string
	put    func(target, secret string) error
	get    func(target string) (string, bool, error)
	del    func(target string) error
}

func New(target string) *Store {
	store := &Store{Target: target}
	bindNative(store)
	return store
}

func Memory() *Store {
	mem := newMemoryBackend()
	return &Store{Target: "memory", put: mem.put, get: mem.get, del: mem.del}
}

func (s *Store) Put(secret string) error {
	if s.put == nil {
		return nil
	}
	return s.put(s.Target, secret)
}

func (s *Store) Get() (string, bool, error) {
	if s.get == nil {
		return "", false, nil
	}
	return s.get(s.Target)
}

func (s *Store) Delete() error {
	if s.del == nil {
		return nil
	}
	return s.del(s.Target)
}

type memoryBackend struct {
	mu   sync.Mutex
	data map[string]string
}

func newMemoryBackend() *memoryBackend {
	return &memoryBackend{data: map[string]string{}}
}

func (m *memoryBackend) put(target, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[target] = secret
	return nil
}

func (m *memoryBackend) get(target string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	secret, ok := m.data[target]
	return secret, ok, nil
}

func (m *memoryBackend) del(target string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, target)
	return nil
}
