// Package system provides platform-specific disk and system probes.
package system

// Volume is free/total space of a mounted filesystem.
type Volume struct {
	MountPoint string  `json:"mount_point"`
	Device     string  `json:"device"`
	FSType     string  `json:"fs_type"`
	Total      int64   `json:"total"`
	Free       int64   `json:"free"` // available to unprivileged users
	Used       int64   `json:"used"`
	UsedPct    float64 `json:"used_pct"`
}
