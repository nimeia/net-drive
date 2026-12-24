package winpolicy

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseDriveListAndCheck(t *testing.T) {
	policy := DrivePolicy{Allowed: parseDriveList("V, W,X")}
	if !policy.Allows("v") || policy.Allows("M") {
		t.Fatalf("allow-list = %+v", policy)
	}
	if err := policy.Check("M"); err == nil {
		t.Fatal("disallowed letter passed")
	}
	forced := DrivePolicy{Forced: "W", Allowed: []string{"V", "W"}}
	if err := forced.Check("V"); err == nil || !forced.Allows("W") {
		t.Fatalf("forced drive = %+v err=%v", forced, err)
	}
	if got := strings.Join(forced.Letters(), ""); got != "W" {
		t.Fatalf("Letters() = %q", got)
	}
}

func TestEnvPolicyFields(t *testing.T) {
	t.Setenv(envAllowedDrives, "R;S")
	t.Setenv(envForcedDrive, "S:")
	policy := DrivePolicy{
		Allowed: parseDriveList(os.Getenv(envAllowedDrives)),
		Forced:  normalizeDrive(os.Getenv(envForcedDrive)),
	}
	if policy.Forced != "S" || !policy.Allows("S") || policy.Allows("R") {
		t.Fatalf("env policy = %+v", policy)
	}
}

func TestPackageWxsExposesSilentDriveProperties(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller path unavailable")
	}
	wxs, err := os.ReadFile(filepath.Join(thisFile, "..", "..", "..", "installer", "Package.wxs"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(wxs)
	for _, needle := range []string{
		`Property Id="ALLOWEDDRIVES"`,
		`Property Id="FORCEDDRIVE"`,
		`Name="AllowedDrives"`,
		`Name="ForcedDrive"`,
		`Component Id="DeveloperMountDrivePolicy"`,
	} {
		if !strings.Contains(body, needle) {
			t.Fatalf("Package.wxs missing %s", needle)
		}
	}
}
