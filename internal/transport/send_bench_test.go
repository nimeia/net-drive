package transport

import (
	"bytes"
	"fmt"
	"testing"

	"developer-mount/internal/protocol"
)

// Reuse a destination buffer to include the cost of writing all the bytes,
// without attributing receiver allocations or network delays to the encoder.
func BenchmarkBinaryFrameSend(b *testing.B) {
	for _, size := range []int{4 << 10, 256 << 10, 1 << 20, 4 << 20} {
		data := bytes.Repeat([]byte{0xa5}, size)
		for _, op := range []struct {
			name    string
			opcode  protocol.Opcode
			flag    uint32
			payload any
		}{
			{"WriteReq", protocol.OpcodeWriteReq, protocol.FlagRequest, protocol.WriteReq{HandleID: 9, Offset: 7, Data: data}},
			{"ReadResp", protocol.OpcodeReadResp, protocol.FlagResponse, protocol.ReadResp{Offset: 7, Data: data}},
		} {
			header := protocol.Header{Channel: protocol.ChannelData, Opcode: op.opcode, Flags: protocol.FlagBinary | op.flag}
			b.Run(fmt.Sprintf("%s/%dKiB", op.name, size>>10), func(b *testing.B) {
				b.Run("Contiguous", func(b *testing.B) {
					var dst bytes.Buffer
					dst.Grow(size + 64)
					b.SetBytes(int64(size))
					b.ReportAllocs()
					for b.Loop() {
						dst.Reset()
						frame, err := EncodeFrame(header, op.payload)
						if err != nil {
							b.Fatal(err)
						}
						if _, err := dst.Write(frame); err != nil {
							b.Fatal(err)
						}
					}
				})
				b.Run("Prepared", func(b *testing.B) {
					var dst bytes.Buffer
					dst.Grow(size + 64)
					b.SetBytes(int64(size))
					b.ReportAllocs()
					for b.Loop() {
						dst.Reset()
						frame, err := PrepareFrame(header, op.payload)
						if err != nil {
							b.Fatal(err)
						}
						if err := frame.Send(&dst); err != nil {
							b.Fatal(err)
						}
					}
				})
			})
		}
	}
}
