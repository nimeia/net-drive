package server

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"developer-mount/internal/protocol"
)

type prefetchPriority int

const (
	prefetchPriorityNormal prefetchPriority = iota
	prefetchPriorityHigh
)

type prefetchJobKind string

const (
	prefetchJobDirSnapshot prefetchJobKind = "dir-snapshot"
	prefetchJobSmallFile   prefetchJobKind = "small-file"
)

type prefetchJob struct {
	priority prefetchPriority
	kind     prefetchJobKind
	nodeID   uint64
	relPath  string
}

type workspaceProfile struct {
	HotDirs            map[string]struct{}
	HotFiles           map[string]struct{}
	IgnoreDirs         map[string]struct{}
	SmallFileThreshold int64
}

func defaultWorkspaceProfile() workspaceProfile {
	return workspaceProfile{
		HotDirs: map[string]struct{}{
			".git": {}, ".vscode": {}, "src": {}, "cmd": {}, "internal": {}, "pkg": {}, "include": {}, "lib": {},
		},
		HotFiles: map[string]struct{}{
			"package.json": {}, "tsconfig.json": {}, "go.mod": {}, "Cargo.toml": {}, "pyproject.toml": {},
			".gitignore": {}, "README.md": {}, "README": {},
		},
		IgnoreDirs: map[string]struct{}{
			"node_modules": {}, "dist": {}, "build": {}, "target": {}, ".venv": {}, "__pycache__": {},
		},
		SmallFileThreshold: 256 * 1024,
	}
}

func inferWorkspaceProfile(rootPath string) workspaceProfile {
	profile := defaultWorkspaceProfile()
	applyGitignore(&profile, rootPath)
	candidates := []string{"web", "app", "apps", "services", "configs", "config", "scripts", "test", "tests"}
	for _, name := range candidates {
		if info, err := os.Stat(filepath.Join(rootPath, name)); err == nil && info.IsDir() {
			profile.HotDirs[name] = struct{}{}
		}
	}
	fileCandidates := []string{"pnpm-lock.yaml", "yarn.lock", "package-lock.json", "requirements.txt", "Makefile", "Taskfile.yml"}
	for _, name := range fileCandidates {
		if info, err := os.Stat(filepath.Join(rootPath, name)); err == nil && !info.IsDir() {
			profile.HotFiles[name] = struct{}{}
		}
	}
	return profile
}

func applyGitignore(profile *workspaceProfile, rootPath string) {
	data, err := os.ReadFile(filepath.Join(rootPath, ".gitignore"))
	if err != nil {
		return
	}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		line = strings.TrimPrefix(line, "/")
		if strings.Contains(line, "*") {
			continue
		}
		dir := strings.TrimSuffix(line, "/")
		if dir == "" || strings.Contains(dir, "/") {
			if strings.HasSuffix(line, "/") {
				base := filepath.Base(strings.TrimSuffix(line, "/"))
				if base != "" && !profile.IsHotDir(base) {
					profile.IgnoreDirs[base] = struct{}{}
				}
			}
			continue
		}
		if profile.IsHotDir(dir) {
			continue
		}
		profile.IgnoreDirs[dir] = struct{}{}
	}
}

func (p *workspaceProfile) AddIgnoreDirs(names []string) {
	if p.IgnoreDirs == nil {
		p.IgnoreDirs = map[string]struct{}{}
	}
	for _, name := range names {
		name = sanitizeIgnoreDir(name)
		if name == "" || p.IsHotDir(name) {
			continue
		}
		p.IgnoreDirs[name] = struct{}{}
	}
}

func (p workspaceProfile) Info() protocol.WorkspaceProfile {
	return protocol.WorkspaceProfile{
		IgnoreDirs: sortedSetKeys(p.IgnoreDirs),
		HotDirs:    sortedSetKeys(p.HotDirs),
	}
}

func (p workspaceProfile) IsHotDir(name string) bool {
	_, ok := p.HotDirs[name]
	return ok
}

func (p workspaceProfile) IsIgnoredDir(name string) bool {
	_, ok := p.IgnoreDirs[name]
	return ok
}

func sanitizeIgnoreDir(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Trim(name, `/\`)
	if name == "" || name == "." || name == ".." {
		return ""
	}
	if strings.ContainsAny(name, `/\`) || len(name) > 64 {
		return ""
	}
	base := filepath.Base(name)
	if base != name {
		return ""
	}
	return name
}

func sortedSetKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (p workspaceProfile) IsHotFile(name string) bool {
	_, ok := p.HotFiles[name]
	return ok
}

func (p workspaceProfile) IsSmallFileCandidate(relPath string, info protocol.NodeInfo) bool {
	if info.FileType != protocol.FileTypeFile {
		return false
	}
	if info.Size > p.SmallFileThreshold {
		return false
	}
	base := filepath.Base(relPath)
	if p.IsHotFile(base) {
		return true
	}
	ext := strings.ToLower(filepath.Ext(base))
	switch ext {
	case ".json", ".ts", ".tsx", ".js", ".jsx", ".py", ".go", ".c", ".cc", ".cpp", ".h", ".hpp", ".rs", ".md", ".toml", ".yml", ".yaml", ".txt", ".lock":
		return true
	default:
		return false
	}
}
