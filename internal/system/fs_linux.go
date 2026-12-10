package system

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

type mount struct{ path, device, fs string }

// mountinfo escapes whitespace and backslashes as octal sequences.
var mountUnescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

func readMounts(r io.Reader) ([]mount, error) {
	var mounts []mount
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), 1<<20)
	for s.Scan() {
		left, right, ok := strings.Cut(s.Text(), " - ")
		if !ok {
			return nil, fmt.Errorf("invalid /proc/self/mountinfo entry")
		}
		fields, fs := strings.Fields(left), strings.Fields(right)
		if len(fields) < 6 || len(fs) < 3 {
			return nil, fmt.Errorf("invalid /proc/self/mountinfo entry")
		}
		mounts = append(mounts, mount{mountUnescape.Replace(fields[4]), mountUnescape.Replace(fs[1]), fs[0]})
	}
	return mounts, s.Err()
}

func mounts() ([]mount, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readMounts(f)
}

func volume(m mount) (Volume, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(m.path, &st); err != nil {
		return Volume{}, err
	}
	bs := int64(st.Bsize)
	v := Volume{MountPoint: m.path, Device: m.device, FSType: m.fs,
		Total: int64(st.Blocks) * bs, Free: int64(st.Bavail) * bs,
		Used: int64(st.Blocks-st.Bfree) * bs}
	if v.Total > 0 {
		v.UsedPct = float64(v.Used) * 100 / float64(v.Total)
	}
	return v, nil
}

func Statfs(path string) (Volume, error) {
	p, err := filepath.Abs(path)
	if err != nil {
		return Volume{}, err
	}
	if p, err = filepath.EvalSymlinks(p); err != nil {
		return Volume{}, err
	}
	ms, err := mounts()
	if err != nil {
		return Volume{}, err
	}
	best := mount{}
	for _, m := range ms {
		if (p == m.path || m.path == "/" || strings.HasPrefix(p, m.path+"/")) && len(m.path) >= len(best.path) {
			best = m
		}
	}
	if best.path == "" {
		return Volume{}, fmt.Errorf("no mount found for %s", p)
	}
	// Probe the requested path, so a vanished or inaccessible path is an error.
	v, err := volume(mount{p, best.device, best.fs})
	v.MountPoint = best.path
	return v, err
}

func Volumes() ([]Volume, error) {
	ms, err := mounts()
	if err != nil {
		return nil, err
	}
	var out []Volume
	seen := map[string]bool{}
	for _, m := range ms {
		if m.path != "/" {
			switch m.fs {
			case "proc", "sysfs", "devtmpfs", "devpts", "tmpfs", "cgroup", "cgroup2", "securityfs", "debugfs", "tracefs", "pstore", "configfs", "mqueue", "hugetlbfs", "autofs", "rpc_pipefs", "binfmt_misc", "nsfs", "nfs", "nfs4", "cifs", "smb3", "9p", "fuse.sshfs":
				continue
			}
		}
		if seen[m.path] {
			continue
		}
		// Containers often bind-mount individual /etc files; these are not
		// separate volumes useful to a disk-usage overview.
		if info, err := os.Stat(m.path); err != nil || !info.IsDir() {
			continue
		}
		v, err := volume(m)
		if err != nil {
			if m.path == "/" {
				return nil, err
			}
			continue
		}
		if v.Total > 0 || m.path == "/" {
			out = append(out, v)
			seen[m.path] = true
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MountPoint < out[j].MountPoint })
	return out, nil
}
