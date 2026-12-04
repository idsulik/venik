package size

import (
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	cases := map[string]int64{
		"1048576": 1 << 20, "100M": 100 << 20, "1.5G": 3 << 29, "500MiB": 500 << 20,
		"2 GB": 2 << 30, "1k": 1024, "0": 0, "10b": 10, "1T": 1 << 40, " 3 mb ": 3 << 20,
	}
	for in, want := range cases {
		got, err := Parse(in)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "abc", "10X", "-5M", "1.2.3G", "M"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q): want error", bad)
		}
	}
}

func TestFormat(t *testing.T) {
	cases := map[int64]string{
		0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536: "1.5 KiB", 100 << 20: "100.0 MiB",
		3 << 29: "1.5 GiB", 1 << 40: "1.0 TiB", 1 << 50: "1.0 PiB", -(2 << 30): "-2.0 GiB",
	}
	for in, want := range cases {
		if got := Format(in); got != want {
			t.Errorf("Format(%d) = %q, want %q", in, got, want)
		}
	}
	if got := FormatSigned(1 << 20); got != "+1.0 MiB" {
		t.Errorf("FormatSigned = %q", got)
	}
	if got := FormatSigned(-1 << 20); got != "-1.0 MiB" {
		t.Errorf("FormatSigned = %q", got)
	}
	if got := FormatSigned(0); got != "0 B" {
		t.Errorf("FormatSigned(0) = %q", got)
	}
}

func TestParseDuration(t *testing.T) {
	day := 24 * time.Hour
	cases := map[string]time.Duration{
		"30d": 30 * day, "2w": 14 * day, "12h": 12 * time.Hour, "1d12h": 36 * time.Hour,
		"90m": 90 * time.Minute, "1.5d": 36 * time.Hour, "1w2d": 9 * day,
	}
	for in, want := range cases {
		got, err := ParseDuration(in)
		if err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "d", "3x", "abc", "5dd"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("ParseDuration(%q): want error", bad)
		}
	}
}
