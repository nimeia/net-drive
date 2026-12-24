package windows

import (
	"strings"
	"testing"
)

func TestNormalizeMountPath(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "empty-is-root", input: "", want: "/"},
		{name: "dot-is-root", input: ".", want: "/"},
		{name: "slashes", input: `\\src\\pkg\\main.go`, want: "/src/pkg/main.go"},
		{name: "relative", input: `src/pkg`, want: "/src/pkg"},
		{name: "dedupe", input: `/src//pkg///main.go`, want: "/src/pkg/main.go"},
		{name: "reject-parent", input: `src/../pkg`, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeMountPath(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NormalizeMountPath(%q) error = nil, want error", tc.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeMountPath(%q) error = %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("NormalizeMountPath(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestNormalizeMountPathPreservesSpaces(t *testing.T) {
	got, err := NormalizeMountPath(`\ leading and trailing .txt `)
	if err != nil {
		t.Fatalf("NormalizeMountPath() error = %v", err)
	}
	if got != "/ leading and trailing .txt " {
		t.Fatalf("NormalizeMountPath() = %q, want preserved spaces", got)
	}
}

func TestJoinMountPath(t *testing.T) {
	if got := JoinMountPath(`/src`, `pkg\\main.go`); got != "/src/pkg/main.go" {
		t.Fatalf("JoinMountPath() = %q, want %q", got, "/src/pkg/main.go")
	}
}

func TestDriveRootAndFileURLAreLocalNotUNC(t *testing.T) {
	if got := DriveRoot("V"); got != `V:\` {
		t.Fatalf("DriveRoot(V) = %q", got)
	}
	if got := DriveRoot("v:\\"); got != `V:\` {
		t.Fatalf("DriveRoot(v:\\) = %q", got)
	}
	if got := DriveRoot(""); got != "" {
		t.Fatalf("DriveRoot(empty) = %q", got)
	}
	url := FileURL("V", "/src/main.go")
	if url != "file:///V:/src/main.go" {
		t.Fatalf("FileURL() = %q", url)
	}
	if got := FileURL("V", "/"); got != "file:///V:/" {
		t.Fatalf("FileURL(root) = %q", got)
	}
	if strings.Contains(url, `\\`) || strings.HasPrefix(DriveRoot("V"), `\\`) {
		t.Fatal("drive letter helpers produced a UNC path")
	}
}
