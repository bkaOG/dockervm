// Package size parses and formats human-readable byte sizes such as
// "512M", "2G", or "1.5GiB".
package size

import (
	"fmt"
	"strconv"
	"strings"
)

// Parse converts a human-readable size string to bytes. Units are binary
// (K = 1024). Accepted suffixes (case-insensitive): B, K/KB/KiB, M/MB/MiB,
// G/GB/GiB, T/TB/TiB. A bare number is interpreted as bytes.
func Parse(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty size string")
	}
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("invalid size %q: missing number", s)
	}
	num, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || num < 0 {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	var mult float64
	switch strings.ToUpper(strings.TrimSpace(s[i:])) {
	case "", "B":
		mult = 1
	case "K", "KB", "KIB":
		mult = 1 << 10
	case "M", "MB", "MIB":
		mult = 1 << 20
	case "G", "GB", "GIB":
		mult = 1 << 30
	case "T", "TB", "TIB":
		mult = 1 << 40
	default:
		return 0, fmt.Errorf("invalid size %q: unknown unit %q", s, s[i:])
	}
	return int64(num * mult), nil
}

// Format renders bytes using the largest binary unit that divides it evenly,
// falling back to plain bytes.
func Format(b int64) string {
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"T", 1 << 40}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}} {
		if b > 0 && b%u.mult == 0 {
			return fmt.Sprintf("%d%s", b/u.mult, u.suffix)
		}
	}
	return fmt.Sprintf("%dB", b)
}
