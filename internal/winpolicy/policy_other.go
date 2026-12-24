//go:build !windows

package winpolicy

func overlayRegistry(policy DrivePolicy) DrivePolicy {
	return policy
}
