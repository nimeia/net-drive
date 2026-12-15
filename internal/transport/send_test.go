package transport

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"developer-mount/internal/protocol"
)

type frameWriter struct {
	bytes.Buffer
	writes []int
	limit  int
	failAt int
}

func (w *frameWriter) Write(p []byte) (int, error) {
	w.writes = append(w.writes, len(p))
	if len(w.writes) == w.failAt {
		n, _ := w.Buffer.Write(p[:3])
		return n, io.ErrClosedPipe
	}
	return w.Buffer.Write(p[:min(len(p), w.limit)])
}

func TestPreparedFrameWire(t *testing.T) {
	data := bytes.Repeat([]byte{0, 1, 255, 128}, 1<<16)
	for _, tc := range []struct {
		name    string
		op      protocol.Opcode
		flags   uint32
		payload any
		borrow  bool
	}{
		{"json", protocol.OpcodeWriteReq, protocol.FlagRequest, protocol.WriteReq{Data: data}, false},
		{"read request", protocol.OpcodeReadReq, protocol.FlagRequest | protocol.FlagBinary, protocol.ReadReq{HandleID: 1, Length: 1 << 22}, false},
		{"eof", protocol.OpcodeReadResp, protocol.FlagResponse | protocol.FlagBinary, protocol.ReadResp{EOF: true}, false},
		{"small", protocol.OpcodeWriteReq, protocol.FlagRequest | protocol.FlagBinary, protocol.WriteReq{Data: data[:inlineDataLimit]}, false},
		{"large write", protocol.OpcodeWriteReq, protocol.FlagRequest | protocol.FlagBinary, protocol.WriteReq{HandleID: 1 << 61, Offset: -5, Data: data[:inlineDataLimit+1]}, true},
		{"large read", protocol.OpcodeReadResp, protocol.FlagResponse | protocol.FlagBinary, protocol.ReadResp{Offset: 1 << 42, EOF: true, Data: data}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := protocol.Header{Channel: protocol.ChannelData, Opcode: tc.op, Flags: tc.flags, RequestID: 42, SessionID: 13}
			want, err := EncodeFrame(header, tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			f, err := PrepareFrame(header, tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			if tc.borrow && (len(f.data) == 0 || &f.data[0] != &data[0]) {
				t.Fatal("large frame copied the payload")
			}
			dst := &frameWriter{limit: len(want)}
			if err := f.Send(dst); err != nil || !bytes.Equal(dst.Bytes(), want) {
				t.Fatalf("wire mismatch: length=%d want=%d err=%v", dst.Len(), len(want), err)
			}
			if tc.borrow {
				if len(dst.writes) != 2 || dst.writes[0] != firstBlockSize {
					t.Fatalf("expected a full first block, got %v", dst.writes)
				}
			} else if len(dst.writes) != 1 {
				t.Fatalf("split small or JSON frame: %v", dst.writes)
			}
		})
	}
}

func TestPreparedFrameWriteErrors(t *testing.T) {
	header := protocol.Header{Channel: protocol.ChannelData, Opcode: protocol.OpcodeWriteReq, Flags: protocol.FlagRequest | protocol.FlagBinary}
	payload := protocol.WriteReq{HandleID: 22, Offset: 17, Data: bytes.Repeat([]byte{1, 5, 9}, 1<<16)}
	want, err := EncodeFrame(header, payload)
	if err != nil {
		t.Fatal(err)
	}
	f, err := PrepareFrame(header, payload)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                   string
		limit, failAt, written int
		err                    error
	}{
		{"short writes", 257, 0, len(want), nil},
		{"no progress", 0, 0, 0, io.ErrShortWrite},
		{"prefix failed", len(want), 1, 3, io.ErrClosedPipe},
		{"tail failed", len(want), 2, firstBlockSize + 3, io.ErrClosedPipe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := &frameWriter{limit: tc.limit, failAt: tc.failAt}
			if err := f.Send(dst); !errors.Is(err, tc.err) || !bytes.Equal(dst.Bytes(), want[:tc.written]) {
				t.Fatalf("written=%d want=%d error=%v", dst.Len(), tc.written, err)
			}
		})
	}
}

func TestPrepareFrameRejectsInvalidBorrowedData(t *testing.T) {
	header := protocol.Header{Channel: protocol.ChannelData, Opcode: protocol.OpcodeWriteReq, Flags: protocol.FlagRequest | protocol.FlagBinary}
	if _, err := PrepareFrame(header, protocol.WriteReq{Data: make([]byte, MaxFrameSize)}); err == nil {
		t.Fatal("borrowed payload bypassed frame length limit")
	}
	if _, err := PrepareFrame(header, protocol.ReadResp{Data: make([]byte, 1<<16)}); err == nil {
		t.Fatal("borrowed payload bypassed opcode validation")
	}
}
