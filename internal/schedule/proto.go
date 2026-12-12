package schedule

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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
}

func readMsg(reader *bufio.Reader) (message, error) {
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return message{}, err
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
