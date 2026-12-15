package schedule

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestControlLineLimit(t *testing.T) {
	const header = "{\"op\":\"redeem\"}"
	const payload = "\x00\n\xffmount"
	line := header + strings.Repeat(" ", maxControlLine-len(header)-1) + "\n"
	for _, size := range []int{43, 4096, 2 * maxControlLine} {
		r := bufio.NewReaderSize(strings.NewReader(line+payload), size)
		if msg, err := readMsg(r); err != nil || msg.Op != opRedeem {
			t.Fatalf("reader %d: at limit got %q, %v", size, msg.Op, err)
		}
		if rest, err := io.ReadAll(r); err != nil || string(rest) != payload {
			t.Fatalf("reader %d: relay bytes %q, %v", size, rest, err)
		}
		for _, input := range []string{" " + line, strings.Repeat(" ", maxControlLine)} {
			r.Reset(strings.NewReader(input))
			if _, err := readMsg(r); !errors.Is(err, errControlTooLarge) {
				t.Fatalf("reader %d: oversized or unterminated input: %v", size, err)
			}
		}
	}
	if err := writeMsg(nil, message{Op: strings.Repeat("x", maxControlLine)}); !errors.Is(err, errControlTooLarge) {
		t.Fatalf("oversized outbound message: %v", err)
	}
}
