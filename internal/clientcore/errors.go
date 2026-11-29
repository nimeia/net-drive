package clientcore

import (
	"errors"
	"fmt"

	"developer-mount/internal/protocol"
)

var ErrNotConnected = errors.New("client is not connected")

type ProtocolError struct {
	Code      protocol.ErrorCode
	Message   string
	Retryable bool
	Details   map[string]any
}

func (e *ProtocolError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return string(e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}
