package winfsp

import "strings"

// WinFsp device names control Explorer drive type. Disk volumes report
// FILE_DEVICE_DISK / DRIVE_FIXED; network volumes report
// FILE_DEVICE_NETWORK_FILE_SYSTEM / DRIVE_REMOTE and require a UNC prefix.
const (
	DeviceNameDisk    = `WinFsp.Disk`
	DeviceNameNetwork = `WinFsp.Net`

	DeviceTypeDisk    = 7    // FILE_DEVICE_DISK
	DeviceTypeNetwork = 0x14 // FILE_DEVICE_NETWORK_FILE_SYSTEM

	FileSystemNameDisk    = "NTFS"
	FileSystemNameNetwork = "devmount"
)

func (c HostConfig) PresentsAsNetwork() bool {
	return c.NetworkVolume || strings.TrimSpace(c.VolumePrefix) != ""
}

func (c HostConfig) DeviceName() string {
	if c.PresentsAsNetwork() {
		return DeviceNameNetwork
	}
	return DeviceNameDisk
}

func (c HostConfig) FileSystemName() string {
	if c.PresentsAsNetwork() {
		return FileSystemNameNetwork
	}
	return FileSystemNameDisk
}

func (c HostConfig) DeviceType() uint32 {
	if c.PresentsAsNetwork() {
		return DeviceTypeNetwork
	}
	return DeviceTypeDisk
}

func (c HostConfig) Remote() bool {
	return c.PresentsAsNetwork()
}

func (c HostConfig) ResolvedVolumePrefix() string {
	if !c.PresentsAsNetwork() {
		return ""
	}
	prefix := strings.TrimSpace(c.VolumePrefix)
	if prefix == "" {
		prefix = DefaultNetworkPrefix(c.MountPoint)
	}
	return normalizeVolumePrefix(prefix)
}

func DefaultNetworkPrefix(mountPoint string) string {
	letter := strings.ToUpper(strings.TrimSpace(mountPoint))
	letter = strings.TrimSuffix(letter, `\`)
	letter = strings.TrimSuffix(letter, ":")
	if len(letter) == 1 && letter[0] >= 'A' && letter[0] <= 'Z' {
		return `devmount\` + letter
	}
	return `devmount\share`
}

func normalizeVolumePrefix(prefix string) string {
	if strings.HasPrefix(prefix, `\\`) {
		return prefix
	}
	prefix = strings.Trim(prefix, `\`)
	if !strings.Contains(prefix, `\`) {
		prefix += `\share`
	}
	return `\\` + prefix
}

func (c HostConfig) FuseOptions() []string {
	opts := []string{
		"-o", "volname=devmount",
		"-o", "FileSystemName=" + c.FileSystemName(),
		// FileInfoTimeout=0 so GetFileAttributes after Flush sees new size/mtime.
		"-o", "FileInfoTimeout=0",
		"-o", "DirInfoTimeout=0",
		"-o", "FlushAndPurgeOnCleanup",
	}
	if prefix := c.ResolvedVolumePrefix(); prefix != "" {
		opts = append(opts, "-o", "VolumePrefix="+prefix)
	}
	if c.DebugLog {
		opts = append(opts, "-d")
	}
	return opts
}
