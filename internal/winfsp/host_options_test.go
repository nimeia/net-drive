package winfsp

import (
	"slices"
	"strings"
	"testing"
)

func TestFuseOptionsDefaultDiskAppearance(t *testing.T) {
	cfg := HostConfig{MountPoint: "V:"}
	opts := cfg.FuseOptions()
	if containsOption(opts, "VolumePrefix=") {
		t.Fatalf("disk FuseOptions included VolumePrefix: %v", opts)
	}
	if cfg.DeviceName() != DeviceNameDisk {
		t.Fatalf("DeviceName() = %q, want %q", cfg.DeviceName(), DeviceNameDisk)
	}
	if cfg.PresentsAsNetwork() || cfg.Remote() || cfg.DeviceType() != DeviceTypeDisk || cfg.FileSystemName() != FileSystemNameDisk {
		t.Fatalf("disk HostConfig appearance = %+v device=%d fs=%s remote=%v", cfg, cfg.DeviceType(), cfg.FileSystemName(), cfg.Remote())
	}
	if !containsOption(opts, "FileSystemName=NTFS") {
		t.Fatalf("disk FuseOptions missing FileSystemName=NTFS: %v", opts)
	}
	if !containsOption(opts, "FileInfoTimeout=0") || !containsOption(opts, "DirInfoTimeout=0") || !containsOption(opts, "FlushAndPurgeOnCleanup") {
		t.Fatalf("disk FuseOptions missing fresh-metadata options: %v", opts)
	}
}

func TestFuseOptionsNetworkVolumeUsesPrefixAndNetDevice(t *testing.T) {
	cfg := HostConfig{MountPoint: "V:", NetworkVolume: true}
	if !cfg.PresentsAsNetwork() || cfg.DeviceName() != DeviceNameNetwork || cfg.DeviceType() != DeviceTypeNetwork || !cfg.Remote() {
		t.Fatalf("network HostConfig appearance device=%s type=%d remote=%v", cfg.DeviceName(), cfg.DeviceType(), cfg.Remote())
	}
	if got := cfg.ResolvedVolumePrefix(); got != `\\devmount\V` {
		t.Fatalf("ResolvedVolumePrefix() = %q", got)
	}
	opts := cfg.FuseOptions()
	if !containsOption(opts, `VolumePrefix=\\devmount\V`) {
		t.Fatalf("network FuseOptions missing VolumePrefix: %v", opts)
	}
	if !containsOption(opts, "FileSystemName=devmount") {
		t.Fatalf("network FuseOptions missing FileSystemName: %v", opts)
	}
}

func TestFuseOptionsLegacyVolumePrefixPresentsAsNetwork(t *testing.T) {
	cfg := HostConfig{MountPoint: "M:", VolumePrefix: "devmount"}
	if !cfg.PresentsAsNetwork() {
		t.Fatal("non-empty VolumePrefix should present as network")
	}
	if got := cfg.ResolvedVolumePrefix(); got != `\\devmount\share` {
		t.Fatalf("ResolvedVolumePrefix() = %q", got)
	}
}

func TestNormalizeVolumePrefix(t *testing.T) {
	if got := normalizeVolumePrefix("devmount"); got != `\\devmount\share` {
		t.Fatalf("normalizeVolumePrefix() = %q", got)
	}
	if got := normalizeVolumePrefix(`\\devmount\workspace`); got != `\\devmount\workspace` {
		t.Fatalf("normalizeVolumePrefix(UNC) = %q", got)
	}
}

func containsOption(opts []string, want string) bool {
	if slices.Contains(opts, want) {
		return true
	}
	for _, opt := range opts {
		if strings.Contains(opt, want) {
			return true
		}
	}
	return false
}
