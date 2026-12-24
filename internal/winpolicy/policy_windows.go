//go:build windows

package winpolicy

import "golang.org/x/sys/windows/registry"

func overlayRegistry(policy DrivePolicy) DrivePolicy {
	readers := []func() (string, string){
		func() (string, string) {
			return readPolicyKey(registry.CURRENT_USER, `Software\nimeia\DeveloperMount`)
		},
		func() (string, string) {
			return readPolicyKey(registry.CURRENT_USER, `Software\Policies\nimeia\DeveloperMount`)
		},
		func() (string, string) {
			return readPolicyKey(registry.LOCAL_MACHINE, `Software\Policies\nimeia\DeveloperMount`)
		},
	}
	for _, reader := range readers {
		allowed, forced := reader()
		if letters := parseDriveList(allowed); len(letters) > 0 {
			policy.Allowed = letters
		}
		if letter := normalizeDrive(forced); letter != "" {
			policy.Forced = letter
		}
	}
	return policy
}

func readPolicyKey(root registry.Key, path string) (allowed, forced string) {
	key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return "", ""
	}
	defer key.Close()
	allowed, _, _ = key.GetStringValue("AllowedDrives")
	forced, _, _ = key.GetStringValue("ForcedDrive")
	return allowed, forced
}
