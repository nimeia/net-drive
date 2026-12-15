package schedule

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"
)

type message struct {
	Op          string   `json:"op"`
	OK          bool     `json:"ok,omitempty"`
	Error       string   `json:"error,omitempty"`
	WorkspaceID string   `json:"workspaceId,omitempty"`
	Credential  string   `json:"credential,omitempty"`
	State       string   `json:"state,omitempty"`
	Ticket      string   `json:"ticket,omitempty"`
	TCP         []string `json:"tcp,omitempty"`
	UDP         []string `json:"udp,omitempty"`
	Path        string   `json:"path,omitempty"`
	Via         string   `json:"via,omitempty"`
	Addr        string   `json:"addr,omitempty"`
	Role        string   `json:"role,omitempty"`
	Confirm     bool     `json:"confirm,omitempty"`
	Discover    bool     `json:"discover,omitempty"`
	Nonce       string   `json:"nonce,omitempty"`
}

// This limit includes the newline and applies only to scheduler JSON.
// After redemption the same reader may already contain raw mount traffic.
const maxControlLine = 64 << 10

var errControlTooLarge = errors.New("scheduler control message exceeds 64 KiB")

func readMsg(reader *bufio.Reader) (message, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		size := len(line) + len(part)
		if size > maxControlLine || (size == maxControlLine && err != nil) {
			return message{}, errControlTooLarge
		}
		if err == bufio.ErrBufferFull {
			line = append(line, part...)
			continue
		}
		if err != nil {
			return message{}, err
		}
		if line == nil {
			line = part
		} else {
			line = append(line, part...)
		}
		break
	}
	var msg message
	if err := json.Unmarshal(bytes.TrimSpace(line), &msg); err != nil {
		return message{}, err
	}
	return msg, nil
}

func writeMsg(conn net.Conn, msg message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(data) >= maxControlLine {
		return errControlTooLarge
	}
	data = append(data, '\n')
	_, err = conn.Write(data)
	return err
}

func dialScheduler(ctx context.Context, addr string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(controlTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	return conn, nil
}

// A canceled operation must interrupt an in-flight read as well as the dial.
// Detach the hook before handing a successful connection to a longer-lived
// registration or splice.
func controlExchange(ctx context.Context, conn net.Conn, reader *bufio.Reader, msg message, punch *net.UDPConn) (message, error) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	var resp message
	err := writeMsg(conn, msg)
	if err == nil {
		resp, err = readMsg(reader)
	}
	if err == nil && resp.Op == opDiscover && msg.Discover {
		sendObservation(punch, conn, resp.Nonce)
		resp, err = readMsg(reader)
	}
	stop()
	if ctx.Err() != nil {
		return message{}, ctx.Err()
	}
	return resp, err
}
