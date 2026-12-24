package windows

import (
	"fmt"
	gopath "path"
	"strings"
)

// NormalizeMountPath converts a WinFsp-style path into a stable absolute mount
// path rooted at "/". Parent traversal outside the mount root is rejected.
func NormalizeMountPath(input string) (string, error) {
	replaced := strings.ReplaceAll(input, "\\", "/")
	if replaced == "" || replaced == "." {
		return "/", nil
	}
	trimmed := strings.TrimPrefix(replaced, "/")
	parts := strings.Split(trimmed, "/")
	cleanParts := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			return "", fmt.Errorf("invalid path %q: parent traversal is not allowed", input)
		default:
			cleanParts = append(cleanParts, part)
		}
	}
	if len(cleanParts) == 0 {
		return "/", nil
	}
	return "/" + gopath.Clean(strings.Join(cleanParts, "/")), nil
}

func SplitMountPath(input string) ([]string, error) {
	normalized, err := NormalizeMountPath(input)
	if err != nil {
		return nil, err
	}
	if normalized == "/" {
		return nil, nil
	}
	return strings.Split(strings.TrimPrefix(normalized, "/"), "/"), nil
}

func JoinMountPath(parent, name string) string {
	normalizedParent, err := NormalizeMountPath(parent)
	if err != nil {
		normalizedParent = "/"
	}
	child := strings.ReplaceAll(name, "\\", "/")
	child = strings.Trim(child, "/")
	joined := normalizedParent
	if child != "" {
		if normalizedParent == "/" {
			joined = "/" + child
		} else {
			joined = normalizedParent + "/" + child
		}
	}
	normalized, err := NormalizeMountPath(joined)
	if err != nil {
		return joined
	}
	return normalized
}

func IsRootPath(input string) bool {
	normalized, err := NormalizeMountPath(input)
	if err != nil {
		return false
	}
	return normalized == "/"
}

func driveLetter(drive string) string {
	letter := strings.ToUpper(strings.TrimSpace(drive))
	letter = strings.TrimSuffix(letter, `\`)
	letter = strings.TrimSuffix(letter, "/")
	letter = strings.TrimSuffix(letter, ":")
	if len(letter) != 1 || letter[0] < 'A' || letter[0] > 'Z' {
		return ""
	}
	return letter
}

// DriveRoot is the local volume root for a drive letter (V:\). Tools that
// refuse UNC paths can open this form.
func DriveRoot(drive string) string {
	letter := driveLetter(drive)
	if letter == "" {
		return ""
	}
	return letter + `:\`
}

// FileURL is a file:// URL for a path on a drive letter, never a UNC share.
func FileURL(drive, mountPath string) string {
	root := DriveRoot(drive)
	if root == "" {
		return ""
	}
	normalized, err := NormalizeMountPath(mountPath)
	if err != nil {
		return ""
	}
	path := strings.ReplaceAll(root, `\`, "/")
	if normalized != "/" {
		path += strings.TrimPrefix(normalized, "/")
	}
	return "file:///" + path
}
