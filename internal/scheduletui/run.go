package scheduletui

import (
	"fmt"
	"io"
	"os"
	"time"

	"developer-mount/internal/schedule"
)

// Options is the live data the console reads. Snapshot must be safe to call
// from the console goroutine.
type Options struct {
	Addr      string
	Started   time.Time
	Snapshot  func() schedule.Snapshot
	FrameWait time.Duration
}

// Run takes over the terminal until the operator quits.
func Run(in, out *os.File, opt Options) error {
	if !IsTerminal(in) || !IsTerminal(out) {
		return fmt.Errorf("tui requires a terminal")
	}
	restore, err := enterConsole(in, out)
	if err != nil {
		return err
	}
	defer restore()

	if _, err := io.WriteString(out, "\x1b[?1049h\x1b[?25l\x1b]0;Developer Mount 中继\x07"); err != nil {
		return err
	}
	defer func() {
		_, _ = io.WriteString(out, "\x1b[?25h\x1b[?1049l")
	}()

	keys := make(chan string, 16)
	go readKeys(in, keys)
	wait := opt.FrameWait
	if wait <= 0 {
		wait = 250 * time.Millisecond
	}
	tick := time.NewTicker(wait)
	defer tick.Stop()

	screen := Screen{Addr: opt.Addr, Started: opt.Started, Width: 80, Height: 24}
	for {
		if w, h := consoleSize(out); w > 0 && h > 0 {
			screen.Width = w
			screen.Height = h
		}
		screen.Now = time.Now()
		if opt.Snapshot != nil {
			screen.Snap = opt.Snapshot()
		}
		if _, err := io.WriteString(out, "\x1b[H"+Render(screen)+"\x1b[J"); err != nil {
			return err
		}
		select {
		case key := <-keys:
			if ApplyKey(&screen, key) {
				return nil
			}
			for {
				select {
				case key = <-keys:
					if ApplyKey(&screen, key) {
						return nil
					}
				default:
					goto drawn
				}
			}
		case <-tick.C:
		}
	drawn:
	}
}

func readKeys(r io.Reader, out chan<- string) {
	buf := make([]byte, 32)
	var pending []byte
	for {
		n, err := r.Read(buf)
		if n > 0 {
			pending = append(pending, buf[:n]...)
			var keys []string
			keys, pending = parseKeys(pending)
			for _, key := range keys {
				out <- key
			}
		}
		if err != nil {
			return
		}
		if len(pending) == 1 && pending[0] == 0x1b {
			out <- "esc"
			pending = nil
		}
	}
}
