// Package size parses and formats byte sizes and human durations.
package size

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Binary units. "M", "MB" and "MiB" all mean 1024*1024: a disk-usage tool
// that mixes decimal and binary units only confuses people.
const (
	KiB int64 = 1 << (10 * (iota + 1))
	MiB
	GiB
	TiB
	PiB
)

var suffixes = map[string]int64{
	"": 1, "b": 1,
	"k": KiB, "kb": KiB, "kib": KiB,
	"m": MiB, "mb": MiB, "mib": MiB,
	"g": GiB, "gb": GiB, "gib": GiB,
	"t": TiB, "tb": TiB, "tib": TiB,
	"p": PiB, "pb": PiB, "pib": PiB,
}

// Parse accepts "1048576", "100M", "1.5G", "500MiB", "2 GB" (case-insensitive).
func Parse(s string) (int64, error) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, fmt.Errorf("empty size")
	}
	i := strings.IndexFunc(t, func(r rune) bool { return !(unicode.IsDigit(r) || r == '.') })
	num, unit := t, ""
	if i >= 0 {
		num, unit = t[:i], strings.ToLower(strings.TrimSpace(t[i:]))
	}
	mult, ok := suffixes[unit]
	if !ok {
		return 0, fmt.Errorf("invalid size %q: unknown unit %q", s, unit)
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	return int64(f * float64(mult)), nil
}

// Format renders bytes with binary units, e.g. "1.5 GiB".
func Format(b int64) string {
	neg := b < 0
	if neg {
		b = -b
	}
	var out string
	switch {
	case b >= PiB:
		out = fmt.Sprintf("%.1f PiB", float64(b)/float64(PiB))
	case b >= TiB:
		out = fmt.Sprintf("%.1f TiB", float64(b)/float64(TiB))
	case b >= GiB:
		out = fmt.Sprintf("%.1f GiB", float64(b)/float64(GiB))
	case b >= MiB:
		out = fmt.Sprintf("%.1f MiB", float64(b)/float64(MiB))
	case b >= KiB:
		out = fmt.Sprintf("%.1f KiB", float64(b)/float64(KiB))
	default:
		out = fmt.Sprintf("%d B", b)
	}
	if neg {
		return "-" + out
	}
	return out
}

// FormatSigned is Format with an explicit "+" for positive values.
func FormatSigned(b int64) string {
	if b > 0 {
		return "+" + Format(b)
	}
	return Format(b)
}

// ParseDuration extends time.ParseDuration with "d" (days) and "w" (weeks),
// e.g. "30d", "2w", "6h", "1d12h".
func ParseDuration(s string) (time.Duration, error) {
	t := strings.TrimSpace(strings.ToLower(s))
	if t == "" {
		return 0, fmt.Errorf("empty duration")
	}
	var total time.Duration
	// Consume leading "<n>d" / "<n>w" groups, hand the rest to time.ParseDuration.
	for {
		i := strings.IndexFunc(t, func(r rune) bool { return !(unicode.IsDigit(r) || r == '.') })
		if i <= 0 || i >= len(t) || (t[i] != 'd' && t[i] != 'w') {
			break
		}
		f, err := strconv.ParseFloat(t[:i], 64)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		unit := 24 * time.Hour
		if t[i] == 'w' {
			unit *= 7
		}
		total += time.Duration(f * float64(unit))
		t = t[i+1:]
	}
	if t != "" {
		d, err := time.ParseDuration(t)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		total += d
	}
	return total, nil
}
