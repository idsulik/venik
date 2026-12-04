// Package render turns scan results into human-readable text or JSON.
package render

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/idsulik/venik/internal/size"
)

// Style controls ANSI colors.
type Style struct{ Color bool }

// StyleFor enables color when f is a terminal, NO_COLOR is unset and
// noColor is false.
func StyleFor(f *os.File, noColor bool) Style {
	if noColor || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return Style{}
	}
	return Style{Color: term.IsTerminal(int(f.Fd()))}
}

const (
	reset   = "\x1b[0m"
	bold    = "\x1b[1m"
	dim     = "\x1b[2m"
	red     = "\x1b[31m"
	green   = "\x1b[32m"
	yellow  = "\x1b[33m"
	blue    = "\x1b[34m"
	magenta = "\x1b[35m"
	cyan    = "\x1b[36m"
)

func (s Style) wrap(code, text string) string {
	if !s.Color || text == "" {
		return text
	}
	return code + text + reset
}

func (s Style) Bold(t string) string    { return s.wrap(bold, t) }
func (s Style) Dim(t string) string     { return s.wrap(dim, t) }
func (s Style) Red(t string) string     { return s.wrap(red, t) }
func (s Style) Green(t string) string   { return s.wrap(green, t) }
func (s Style) Yellow(t string) string  { return s.wrap(yellow, t) }
func (s Style) Blue(t string) string    { return s.wrap(bold+blue, t) }
func (s Style) Cyan(t string) string    { return s.wrap(cyan, t) }
func (s Style) Magenta(t string) string { return s.wrap(magenta, t) }

// Size formats a byte count right-aligned and colored by magnitude.
func (s Style) Size(b int64) string {
	t := fmt.Sprintf("%10s", size.Format(b))
	switch {
	case b >= 10*size.GiB:
		return s.Red(t)
	case b >= size.GiB:
		return s.Yellow(t)
	default:
		return t
	}
}

// Bar renders a fixed-width bar for a fraction in [0,1] using 1/8 blocks.
func Bar(frac float64, width int) string {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	eighths := int(frac*float64(width*8) + 0.5)
	full, rem := eighths/8, eighths%8
	var b strings.Builder
	b.WriteString(strings.Repeat("█", full))
	if rem > 0 {
		b.WriteRune([]rune(" ▏▎▍▌▋▊▉")[rem])
		full++
	}
	b.WriteString(strings.Repeat(" ", width-full))
	return b.String()
}

// JSON writes v as indented JSON.
func JSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// Pct formats part/whole as a percentage.
func Pct(part, whole int64) string {
	if whole <= 0 {
		return "     -"
	}
	return fmt.Sprintf("%5.1f%%", float64(part)*100/float64(whole))
}
