//go:build windows

package windows

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestLiveGetDriveTypeFixed(t *testing.T) {
	drive := os.Getenv("DEVMOUNT_TEST_DRIVE")
	if drive == "" {
		t.Skip("set DEVMOUNT_TEST_DRIVE to a mounted Developer Mount letter (for example V) to verify GetDriveType")
	}
	root := DriveRoot(drive)
	if root == "" {
		t.Fatalf("DEVMOUNT_TEST_DRIVE=%q is not a drive letter", drive)
	}
	got := windows.GetDriveType(windows.StringToUTF16Ptr(root))
	if got != windows.DRIVE_FIXED {
		t.Fatalf("GetDriveType(%s) = %d, want DRIVE_FIXED (%d)", root, got, windows.DRIVE_FIXED)
	}
}
