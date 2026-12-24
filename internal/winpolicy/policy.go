package winpolicy

import (
	"fmt"
	"os"
	"strings"
	"unicode"
)

const (
	envAllowedDrives = "DEVMOUNT_ALLOWED_DRIVES"
	envForcedDrive   = "DEVMOUNT_FORCED_DRIVE"
)

var defaultLetters = []string{"V", "M", "R", "W"}

// DrivePolicy is the enterprise allow-list / pin for the mounted letter.
// An empty Allowed list means every letter A–Z is permitted unless Forced is set.
type DrivePolicy struct {
	Allowed []string `json:"allowed"`
	Forced  string   `json:"forced,omitempty"`
}

var loadImpl = loadPolicy

func Load() DrivePolicy {
	return loadImpl()
}

func loadPolicy() DrivePolicy {
	policy := DrivePolicy{
		Allowed: parseDriveList(os.Getenv(envAllowedDrives)),
		Forced:  normalizeDrive(os.Getenv(envForcedDrive)),
	}
	return overlayRegistry(policy)
}

func (p DrivePolicy) Allows(letter string) bool {
	letter = normalizeDrive(letter)
	if letter == "" {
		return false
	}
	if p.Forced != "" {
		return letter == p.Forced
	}
	if len(p.Allowed) == 0 {
		return true
	}
	for _, allowed := range p.Allowed {
		if allowed == letter {
			return true
		}
	}
	return false
}

func (p DrivePolicy) Check(letter string) error {
	letter = normalizeDrive(letter)
	if letter == "" {
		return fmt.Errorf("请选择有效盘符")
	}
	if p.Forced != "" && letter != p.Forced {
		return fmt.Errorf("策略要求使用盘符 %s:", p.Forced)
	}
	if !p.Allows(letter) {
		return fmt.Errorf("策略不允许盘符 %s:", letter)
	}
	return nil
}

func (p DrivePolicy) Letters() []string {
	if p.Forced != "" {
		return []string{p.Forced}
	}
	if len(p.Allowed) == 0 {
		return append([]string(nil), defaultLetters...)
	}
	out := make([]string, 0, len(p.Allowed))
	seen := map[string]bool{}
	for _, letter := range p.Allowed {
		if seen[letter] {
			continue
		}
		seen[letter] = true
		out = append(out, letter)
	}
	return out
}

func parseDriveList(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '|'
	}) {
		letter := normalizeDrive(part)
		if letter == "" || seen[letter] {
			continue
		}
		seen[letter] = true
		out = append(out, letter)
	}
	if out == nil {
		for _, r := range strings.ToUpper(value) {
			if r >= 'A' && r <= 'Z' {
				letter := string(r)
				if seen[letter] {
					continue
				}
				seen[letter] = true
				out = append(out, letter)
			}
		}
	}
	return out
}

func normalizeDrive(value string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	value = strings.TrimSuffix(value, ":")
	value = strings.TrimSuffix(value, `\`)
	if len(value) != 1 {
		return ""
	}
	r := rune(value[0])
	if r < 'A' || r > 'Z' || unicode.IsDigit(r) {
		return ""
	}
	return value
}
