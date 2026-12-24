//go:build !windows

package wincred

func bindNative(store *Store) {
	mem := newMemoryBackend()
	store.put = mem.put
	store.get = mem.get
	store.del = mem.del
}
