package schedule

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSnapshotRecordsWorkspaceAndPathWithoutCredential(t *testing.T) {
	const (
		credential = "relay-registration-credential"
		mountToken = "integration-test-token"
		id         = "lab-workspace"
		tcpAddr    = "203.0.113.10:17890"
	)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	svc := NewService()
	go func() { _ = svc.Serve(ln) }()

	registerConn := dialTestScheduler(t, ln.Addr().String())
	t.Cleanup(func() { _ = registerConn.Close() })
	if err := writeMsg(registerConn, message{
		Op:          opRegister,
		WorkspaceID: id,
		Credential:  credential,
		TCP:         []string{tcpAddr},
		UDP:         []string{"203.0.113.10:40000"},
	}); err != nil {
		t.Fatalf("register write error = %v", err)
	}
	registerReader := bufio.NewReader(registerConn)
	registered, err := readMsg(registerReader)
	if err != nil {
		t.Fatalf("register read error = %v", err)
	}
	if !registered.OK || registered.WorkspaceID != id || registered.State != stateOnline {
		t.Fatalf("register response = %+v", registered)
	}

	rejected := dialTestScheduler(t, ln.Addr().String())
	if err := writeMsg(rejected, message{Op: opRegister, WorkspaceID: id, Credential: mountToken}); err != nil {
		t.Fatalf("reject write error = %v", err)
	}
	rejection, err := readMsg(bufio.NewReader(rejected))
	_ = rejected.Close()
	if err != nil {
		t.Fatalf("reject read error = %v", err)
	}
	if rejection.OK || rejection.Error == "" {
		t.Fatalf("reject response = %+v", rejection)
	}

	snap := svc.Snapshot()
	if len(snap.Workspaces) != 1 {
		t.Fatalf("workspaces = %+v", snap.Workspaces)
	}
	got := snap.Workspaces[0]
	if got.ID != id || got.State != stateOnline || len(got.TCP) != 1 || got.TCP[0] != tcpAddr {
		t.Fatalf("workspace = %+v", got)
	}
	if got.Since.IsZero() {
		t.Fatal("registration time is empty")
	}
	assertNoSecret(t, snap, credential, mountToken)
	if !hasEvent(snap.Events, "register", id) || !hasEvent(snap.Events, "reject", id) {
		t.Fatalf("events = %+v", snap.Events)
	}

	attachConn := dialTestScheduler(t, ln.Addr().String())
	t.Cleanup(func() { _ = attachConn.Close() })
	if err := writeMsg(attachConn, message{Op: opAttach, WorkspaceID: id, TCP: []string{"198.51.100.8:9"}}); err != nil {
		t.Fatalf("attach write error = %v", err)
	}
	attached, err := readMsg(bufio.NewReader(attachConn))
	if err != nil {
		t.Fatalf("attach read error = %v", err)
	}
	if !attached.OK || attached.Ticket == "" {
		t.Fatalf("attach response = %+v", attached)
	}

	decideConn := dialTestScheduler(t, ln.Addr().String())
	t.Cleanup(func() { _ = decideConn.Close() })
	if err := writeMsg(decideConn, message{
		Op:     opDecide,
		Ticket: attached.Ticket,
		Path:   "relay",
		Via:    "tcp",
	}); err != nil {
		t.Fatalf("decide write error = %v", err)
	}
	decided, err := readMsg(bufio.NewReader(decideConn))
	if err != nil {
		t.Fatalf("decide read error = %v", err)
	}
	if !decided.OK || decided.Path != "relay" {
		t.Fatalf("decide response = %+v", decided)
	}

	snap = svc.Snapshot()
	if len(snap.Sessions) != 1 {
		t.Fatalf("sessions = %+v", snap.Sessions)
	}
	session := snap.Sessions[0]
	if session.WorkspaceID != id || session.Path != "relay" || session.Via != "tcp" || session.Phase != "relay" {
		t.Fatalf("session = %+v", session)
	}
	if session.Ticket != attached.Ticket {
		t.Fatalf("ticket = %s, want %s", session.Ticket, attached.Ticket)
	}
	assertNoSecret(t, snap, credential, mountToken)
	if !hasEvent(snap.Events, "attach", id) || !hasEvent(snap.Events, "decide", id) {
		t.Fatalf("events = %+v", snap.Events)
	}

	client := dialTestScheduler(t, ln.Addr().String())
	workspace := dialTestScheduler(t, ln.Addr().String())
	t.Cleanup(func() {
		_ = client.Close()
		_ = workspace.Close()
	})
	if err := writeMsg(client, message{Op: opRedeem, Ticket: attached.Ticket, Role: "client"}); err != nil {
		t.Fatalf("client redeem write error = %v", err)
	}
	clientReader := bufio.NewReader(client)
	clientRedeem, err := readMsg(clientReader)
	if err != nil || !clientRedeem.OK {
		t.Fatalf("client redeem = %+v error=%v", clientRedeem, err)
	}
	if err := writeMsg(workspace, message{Op: opRedeem, Ticket: attached.Ticket, Role: "workspace"}); err != nil {
		t.Fatalf("workspace redeem write error = %v", err)
	}
	workspaceReader := bufio.NewReader(workspace)
	workspaceRedeem, err := readMsg(workspaceReader)
	if err != nil || !workspaceRedeem.OK {
		t.Fatalf("workspace redeem = %+v error=%v", workspaceRedeem, err)
	}
	if _, err := client.Write([]byte("abc")); err != nil {
		t.Fatalf("client write error = %v", err)
	}
	_ = workspace.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 3)
	if _, err := io.ReadFull(workspaceReader, buf); err != nil {
		t.Fatalf("workspace read error = %v", err)
	}
	if string(buf) != "abc" {
		t.Fatalf("relayed bytes = %q", buf)
	}
	_ = client.Close()
	_ = workspace.Close()

	deadline := time.Now().Add(2 * time.Second)
	for {
		snap = svc.Snapshot()
		if snap.RelayBytes >= 3 && len(snap.Sessions) == 1 && snap.Sessions[0].Phase == "closed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("snapshot after splice = %+v", snap)
		}
		time.Sleep(15 * time.Millisecond)
	}
	assertNoSecret(t, snap, credential, mountToken)
}

func TestEventLogKeepsRecentEntries(t *testing.T) {
	svc := NewService()
	for i := 0; i < eventLimit+25; i++ {
		svc.note(Event{Kind: "register", WorkspaceID: strconv.Itoa(i)})
	}
	snap := svc.Snapshot()
	if len(snap.Events) != eventLimit {
		t.Fatalf("events = %d, want %d", len(snap.Events), eventLimit)
	}
	if snap.Events[0].WorkspaceID != "25" {
		t.Fatalf("oldest workspace = %s", snap.Events[0].WorkspaceID)
	}
	if snap.Events[len(snap.Events)-1].WorkspaceID != strconv.Itoa(eventLimit+24) {
		t.Fatalf("newest workspace = %s", snap.Events[len(snap.Events)-1].WorkspaceID)
	}
}

func dialTestScheduler(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial(%s) error = %v", addr, err)
	}
	return conn
}

func hasEvent(events []Event, kind, workspaceID string) bool {
	for _, ev := range events {
		if ev.Kind == kind && ev.WorkspaceID == workspaceID {
			return true
		}
	}
	return false
}

func assertNoSecret(t *testing.T, snap Snapshot, secrets ...string) {
	t.Helper()
	blob := fmt.Sprintf("%+v", snap)
	for _, secret := range secrets {
		if secret != "" && strings.Contains(blob, secret) {
			t.Fatalf("snapshot contains secret %q\n%s", secret, blob)
		}
	}
}
