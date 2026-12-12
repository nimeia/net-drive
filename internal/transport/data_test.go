package transport

import (
	"bytes"
	"reflect"
	"testing"

	"developer-mount/internal/protocol"
)

func TestBinaryDataRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		op      protocol.Opcode
		flags   uint32
		payload any
	}{
		{protocol.OpcodeReadReq, protocol.FlagRequest, protocol.ReadReq{HandleID: 1<<63 + 3, Offset: 1 << 44, Length: 1 << 22}},
		{protocol.OpcodeWriteReq, protocol.FlagRequest, protocol.WriteReq{HandleID: 1<<63 + 5, Offset: -1, Data: []byte{0, 1, 255}}},
		{protocol.OpcodeReadResp, protocol.FlagResponse, protocol.ReadResp{Offset: 3, EOF: true, Data: []byte{0, 255}}},
		{protocol.OpcodeReadResp, protocol.FlagResponse, protocol.ReadResp{Offset: 7, Data: []byte{}}},
	} {
		header := protocol.Header{Channel: protocol.ChannelData, Opcode: tc.op, Flags: tc.flags | protocol.FlagBinary}
		frame, err := EncodeFrame(header, tc.payload)
		if err != nil {
			t.Fatal(err)
		}
		h, p, err := DecodeFrame(bytes.NewReader(frame))
		if err != nil {
			t.Fatal(err)
		}
		var got any
		switch tc.op {
		case protocol.OpcodeReadReq:
			got, err = DecodeReadRequest(h, p)
		case protocol.OpcodeWriteReq:
			got, err = DecodeWriteRequest(h, p)
		case protocol.OpcodeReadResp:
			got, err = DecodeReadResponse(h, p)
		}
		if err != nil || !reflect.DeepEqual(got, tc.payload) {
			t.Fatalf("got %+v want %+v error %v", got, tc.payload, err)
		}
	}
}

func TestBinaryDataRejectsInvalidFrames(t *testing.T) {
	h := protocol.Header{Channel: protocol.ChannelData, Opcode: protocol.OpcodeReadReq, Flags: protocol.FlagRequest | protocol.FlagBinary}
	for _, n := range []int{0, 19, 21} {
		if _, err := DecodeReadRequest(h, make([]byte, n)); err == nil {
			t.Errorf("accepted read length %d", n)
		}
	}
	if _, err := EncodeFrame(h, protocol.WriteReq{}); err == nil {
		t.Error("accepted mismatched opcode")
	}
	h.Opcode = protocol.OpcodeWriteReq
	if _, err := DecodeWriteRequest(h, make([]byte, 15)); err == nil {
		t.Error("accepted truncated write")
	}
	if _, err := EncodeFrame(h, protocol.WriteReq{Data: make([]byte, MaxFrameSize)}); err == nil {
		t.Error("accepted oversized write")
	}
	h.Opcode, h.Flags = protocol.OpcodeReadResp, protocol.FlagResponse|protocol.FlagBinary
	for _, buf := range [][]byte{make([]byte, 8), append(make([]byte, 8), 2)} {
		if _, err := DecodeReadResponse(h, buf); err == nil {
			t.Error("accepted invalid read reply")
		}
	}
}

func BenchmarkWriteFrameRoundTrip(b *testing.B) {
	payload := protocol.WriteReq{HandleID: 1, Offset: 1024, Data: bytes.Repeat([]byte{22}, 1<<20)}
	for _, tc := range []struct {
		name string
		flag uint32
	}{{"JSON", 0}, {"Binary", protocol.FlagBinary}} {
		b.Run(tc.name, func(b *testing.B) {
			header := protocol.Header{Channel: protocol.ChannelData, Opcode: protocol.OpcodeWriteReq, Flags: protocol.FlagRequest | tc.flag}
			b.SetBytes(int64(len(payload.Data)))
			b.ReportAllocs()
			var size int
			for b.Loop() {
				frame, err := EncodeFrame(header, payload)
				if err != nil {
					b.Fatal(err)
				}
				size = len(frame)
				h, p, err := DecodeFrame(bytes.NewReader(frame))
				if err != nil {
					b.Fatal(err)
				}
				w, err := DecodeWriteRequest(h, p)
				if err != nil || len(w.Data) != len(payload.Data) {
					b.Fatal("bad write")
				}
			}
			b.ReportMetric(float64(size), "wire-B/op")
		})
	}
}
