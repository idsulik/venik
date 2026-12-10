package system

import (
	"strings"
	"testing"
)

func TestMountinfo(t *testing.T) {
	ms, err := readMounts(strings.NewReader("36 25 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw\n" +
		`40 36 8:2 / /media/my\040disk rw - btrfs /dev/disk\134name rw` + "\n"))
	if err != nil || len(ms) != 2 {
		t.Fatalf("mounts = %+v, %v", ms, err)
	}
	if ms[1] != (mount{"/media/my disk", `/dev/disk\name`, "btrfs"}) {
		t.Errorf("escaped mount = %+v", ms[1])
	}
	if _, err := readMounts(strings.NewReader("broken entry\n")); err == nil {
		t.Error("malformed mountinfo accepted")
	}
}

func TestLinuxProbes(t *testing.T) {
	if _, err := Statfs(t.TempDir() + "/missing"); err == nil {
		t.Error("missing path should fail")
	}
	if fda := CheckFDA(); fda.LikelyMissing || len(fda.Checked) > 0 {
		t.Errorf("macOS permissions probed on Linux: %+v", fda)
	}
}
