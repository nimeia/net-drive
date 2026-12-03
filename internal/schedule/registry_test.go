package schedule

import (
	"strings"
	"testing"
)

func TestRegistryRejectsUsedTicketAndMountToken(t *testing.T) {
	const relayCredential = "relay-registration-credential"
	const mountToken = "integration-test-token"

	registry := NewRegistry()
	if err := registry.Register("workspace", ""); err == nil {
		t.Fatal("Register() accepted an empty credential")
	}
	if err := registry.Register("workspace", relayCredential); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if registry.Authorize("workspace", mountToken) {
		t.Fatal("Authorize() accepted the mount token as the registration credential")
	}
	if !registry.Authorize("workspace", relayCredential) {
		t.Fatal("Authorize() rejected the relay credential")
	}
	if err := registry.Register("workspace", mountToken); err == nil {
		t.Fatal("Register() replaced the relay credential with the mount token")
	}

	first, err := registry.Issue("workspace")
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	second, err := registry.Issue("workspace")
	if err != nil {
		t.Fatalf("Issue() second ticket error = %v", err)
	}
	if first == "" || first == second {
		t.Fatalf("tickets = %q and %q, want two distinct tickets", first, second)
	}
	if err := registry.Consume(first); err != nil {
		t.Fatalf("Consume() first use error = %v", err)
	}
	err = registry.Consume(first)
	if err == nil || !strings.Contains(err.Error(), "ticket used") {
		t.Fatalf("Consume() second use error = %v, want ticket used", err)
	}
	if err := registry.Consume(second); err != nil {
		t.Fatalf("Consume() concurrent ticket error = %v", err)
	}
}
