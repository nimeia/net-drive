package transport

import (
	"encoding/binary"
	"fmt"

	"developer-mount/internal/protocol"
)

// binary-data-v1 uses the enclosing frame length for the data size.
// Decoded slices borrow the frame, which DecodeFrame allocates per message.
const (
	readRequestSize = 20 // handle, offset, length
	writePrefixSize = 16 // handle, offset
	readPrefixSize  = 9  // offset, EOF
)

func encodeBinaryFrame(header protocol.Header, payload any, borrow bool) (PreparedFrame, error) {
	if header.Channel != protocol.ChannelData {
		return PreparedFrame{}, fmt.Errorf("binary frame on channel %d", header.Channel)
	}
	var first uint64
	var offset int64
	var data []byte
	var size int
	switch p := payload.(type) {
	case protocol.ReadReq:
		if header.Opcode == protocol.OpcodeReadReq && header.Flags == protocol.FlagRequest|protocol.FlagBinary {
			first, offset, size = p.HandleID, p.Offset, readRequestSize
		}
	case protocol.WriteReq:
		if header.Opcode == protocol.OpcodeWriteReq && header.Flags == protocol.FlagRequest|protocol.FlagBinary {
			first, offset, data, size = p.HandleID, p.Offset, p.Data, writePrefixSize
		}
	case protocol.ReadResp:
		if header.Opcode == protocol.OpcodeReadResp && header.Flags == protocol.FlagResponse|protocol.FlagBinary {
			first, data, size = uint64(p.Offset), p.Data, readPrefixSize
		}
	}
	if size == 0 {
		return PreparedFrame{}, fmt.Errorf("invalid binary frame for opcode %d and payload %T", header.Opcode, payload)
	}
	var borrowed []byte
	if borrow && len(data) > inlineDataLimit {
		borrowed, data = data, nil
	}
	frame, err := allocateFrame(header, size+len(data), len(borrowed))
	if err != nil {
		return PreparedFrame{}, err
	}
	body := frame[4+protocol.HeaderLength:]
	binary.BigEndian.PutUint64(body, first)
	if header.Opcode == protocol.OpcodeReadResp {
		if payload.(protocol.ReadResp).EOF {
			body[8] = 1
		}
	} else {
		binary.BigEndian.PutUint64(body[8:], uint64(offset))
		if header.Opcode == protocol.OpcodeReadReq {
			binary.BigEndian.PutUint32(body[16:], payload.(protocol.ReadReq).Length)
		}
	}
	copy(body[size:], data)
	return PreparedFrame{prefix: frame, data: borrowed}, nil
}

func DecodeReadRequest(header protocol.Header, body []byte) (protocol.ReadReq, error) {
	if header.Flags&protocol.FlagBinary == 0 {
		return DecodePayload[protocol.ReadReq](body)
	}
	if len(body) != readRequestSize {
		return protocol.ReadReq{}, fmt.Errorf("invalid binary read request length %d", len(body))
	}
	return protocol.ReadReq{HandleID: binary.BigEndian.Uint64(body), Offset: int64(binary.BigEndian.Uint64(body[8:])), Length: binary.BigEndian.Uint32(body[16:])}, nil
}

func DecodeWriteRequest(header protocol.Header, body []byte) (protocol.WriteReq, error) {
	if header.Flags&protocol.FlagBinary == 0 {
		return DecodePayload[protocol.WriteReq](body)
	}
	if len(body) < writePrefixSize {
		return protocol.WriteReq{}, fmt.Errorf("invalid binary write request length %d", len(body))
	}
	return protocol.WriteReq{HandleID: binary.BigEndian.Uint64(body), Offset: int64(binary.BigEndian.Uint64(body[8:])), Data: body[writePrefixSize:]}, nil
}

func DecodeReadResponse(header protocol.Header, body []byte) (protocol.ReadResp, error) {
	if header.Flags&protocol.FlagBinary == 0 {
		return DecodePayload[protocol.ReadResp](body)
	}
	if len(body) < readPrefixSize || body[8] > 1 {
		return protocol.ReadResp{}, fmt.Errorf("invalid binary read response")
	}
	return protocol.ReadResp{Offset: int64(binary.BigEndian.Uint64(body)), EOF: body[8] != 0, Data: body[readPrefixSize:]}, nil
}
