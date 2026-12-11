package servertui

// parseKeys splits terminal input into operator keys. An incomplete escape
// sequence is returned in rest so the next read can finish it.
func parseKeys(buf []byte) (keys []string, rest []byte) {
	i := 0
	for i < len(buf) {
		if buf[i] == 0x1b {
			if i+1 >= len(buf) {
				return keys, buf[i:]
			}
			if buf[i+1] != '[' {
				keys = append(keys, "esc")
				i++
				continue
			}
			if i+2 >= len(buf) {
				return keys, buf[i:]
			}
			switch buf[i+2] {
			case 'A':
				keys = append(keys, "up")
			case 'B':
				keys = append(keys, "down")
			case 'H':
				keys = append(keys, "home")
			case 'F':
				keys = append(keys, "end")
			default:
				keys = append(keys, "esc")
				i++
				continue
			}
			i += 3
			continue
		}
		switch buf[i] {
		case 3:
			keys = append(keys, "ctrl-c")
		case 'q', 'Q':
			keys = append(keys, "q")
		case '?':
			keys = append(keys, "?")
		case 'j':
			keys = append(keys, "j")
		case 'k':
			keys = append(keys, "k")
		case 'g':
			keys = append(keys, "g")
		case 'G':
			keys = append(keys, "G")
		case '1':
			keys = append(keys, "1")
		case '2':
			keys = append(keys, "2")
		}
		i++
	}
	return keys, nil
}
