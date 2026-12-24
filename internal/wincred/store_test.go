package wincred

import "testing"

func TestMemoryStorePutGetDelete(t *testing.T) {
	store := Memory()
	if _, ok, err := store.Get(); err != nil || ok {
		t.Fatalf("empty get ok=%v err=%v", ok, err)
	}
	if err := store.Put("secret-token-value"); err != nil {
		t.Fatalf("Put error = %v", err)
	}
	got, ok, err := store.Get()
	if err != nil || !ok || got != "secret-token-value" {
		t.Fatalf("Get() = %q ok=%v err=%v", got, ok, err)
	}
	if err := store.Delete(); err != nil {
		t.Fatalf("Delete error = %v", err)
	}
	if _, ok, err := store.Get(); err != nil || ok {
		t.Fatalf("after delete ok=%v err=%v", ok, err)
	}
}
