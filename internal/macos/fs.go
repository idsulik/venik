// Package macos holds macOS-specific probes: volume space, Time Machine
// local snapshots and well-known heavy locations.
package macos

import (
	"bytes"
	"sort"

	"golang.org/x/sys/unix"
)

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

func cstr(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

func fromStatfs(st *unix.Statfs_t) Volume {
	bs := int64(st.Bsize)
	v := Volume{
		MountPoint: cstr(st.Mntonname[:]),
		Device:     cstr(st.Mntfromname[:]),
		FSType:     cstr(st.Fstypename[:]),
		Total:      int64(st.Blocks) * bs,
		Free:       int64(st.Bavail) * bs,
	}
	v.Used = v.Total - int64(st.Bfree)*bs
	if v.Total > 0 {
		v.UsedPct = float64(v.Used) * 100 / float64(v.Total)
	}
	return v
}

// Statfs returns space info for the filesystem containing path.
func Statfs(path string) (Volume, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return Volume{}, err
	}
	return fromStatfs(&st), nil
}

// Volumes lists user-visible local volumes (like Finder/df would), always
// including "/". APFS system helper volumes (VM, Preboot, ...) are hidden.
func Volumes() ([]Volume, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	buf := make([]unix.Statfs_t, n)
	n, err = unix.Getfsstat(buf, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	var out []Volume
	for i := range buf[:n] {
		st := &buf[i]
		mp := cstr(st.Mntonname[:])
		local := st.Flags&unix.MNT_LOCAL != 0
		hidden := st.Flags&unix.MNT_DONTBROWSE != 0
		if mp != "/" && (!local || hidden || st.Blocks == 0) {
			continue
		}
		switch cstr(st.Fstypename[:]) {
		case "devfs", "autofs", "nullfs":
			continue
		}
		out = append(out, fromStatfs(st))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MountPoint < out[j].MountPoint })
	return out, nil
}
