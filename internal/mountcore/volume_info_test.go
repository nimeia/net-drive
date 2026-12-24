package mountcore

import "testing"

func TestVolumeInfoDefaultDiskAppearance(t *testing.T) {
	mount := New(nil, Options{RootNodeID: 1, VolumeName: "devmount"})
	info := mount.VolumeInfo()
	if info.Remote || info.DeviceType != DeviceTypeDisk || info.FileSystemName != FileSystemNTFS {
		t.Fatalf("disk VolumeInfo = %+v", info)
	}
	if info.Name != "devmount" || info.MaxComponentLength != 255 {
		t.Fatalf("VolumeInfo label = %+v", info)
	}
}

func TestVolumeInfoNetworkVolumeFlags(t *testing.T) {
	mount := New(nil, Options{RootNodeID: 1, VolumeName: "devmount", NetworkVolume: true})
	info := mount.VolumeInfo()
	if !info.Remote || info.DeviceType != DeviceTypeNetwork || info.FileSystemName != FileSystemNetwork {
		t.Fatalf("network VolumeInfo = %+v", info)
	}
}
