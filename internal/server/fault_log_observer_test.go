package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"testing"
)

func TestFaultLogObserverSuppressesExpectedConnectionErrors(t *testing.T) {
	obs := &faultLogObserver{}
	cases := []error{
		net.ErrClosed,
		io.EOF,
		io.ErrUnexpectedEOF,
		errors.New("write tcp 127.0.0.1:1->127.0.0.1:2: write: broken pipe"),
		errors.New("read tcp 127.0.0.1:1->127.0.0.1:2: connection reset by peer"),
		fmt.Errorf("read tcp 127.0.0.1:1->127.0.0.1:2: %w", os.ErrDeadlineExceeded),
		&net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded},
	}
	for _, err := range cases {
		if !obs.observeSuppressed(err) {
			t.Fatalf("observeSuppressed(%v) = false, want true", err)
		}
	}
	if obs.observeSuppressed(errors.New("boom")) {
		t.Fatal("observeSuppressed(unexpected) = true, want false")
	}
	obs.observeLogged()
	snap := obs.Snapshot()
	if snap.SuppressedNetClosed != 1 || snap.SuppressedEOF != 1 || snap.SuppressedUnexpectedEOF != 1 || snap.SuppressedBrokenPipe != 1 || snap.SuppressedConnReset != 1 || snap.SuppressedReadTimeout != 2 || snap.Logged != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestSuppressedConnectionResetDoesNotLog(t *testing.T) {
	var buf bytes.Buffer
	original := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(original)
	srv := New("127.0.0.1:0")
	srv.noteConnectionFault(errors.New("wsarecv: An existing connection was forcibly closed by the remote host."))
	stats := srv.Faults.Snapshot()
	if stats.SuppressedConnReset != 1 || stats.Logged != 0 || buf.Len() > 0 {
		t.Fatalf("snapshot=%+v logs=%q", stats, buf.String())
	}
}
