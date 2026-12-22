package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// number writes a count with its thousands apart.
func number(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return number(n) + " " + what
}

func trim(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func megabytes(mb float64) string {
	if mb < 10 {
		return fmt.Sprintf("%.1f MB", mb)
	}
	return number(int(mb+0.5)) + " MB"
}

func millis(ms float64) string {
	if ms < 10 {
		return trim(float64(int(ms*100+0.5)) / 100)
	}
	return number(int(ms + 0.5))
}

// spell writes a duration in its two largest units.
func spell(d time.Duration) string {
	s := int(d.Seconds() + 0.5)
	units := []struct {
		name string
		size int
	}{{"d", 86400}, {"h", 3600}, {"min", 60}, {"s", 1}}
	var out []string
	for i, u := range units {
		if n := s / u.size; n > 0 {
			out = append(out, fmt.Sprintf("%d %s", n, u.name))
			s -= n * u.size
			if i+1 < len(units) {
				if n = s / units[i+1].size; n > 0 {
					out = append(out, fmt.Sprintf("%d %s", n, units[i+1].name))
				}
			}
			break
		}
	}
	if len(out) == 0 {
		return "0 s"
	}
	return strings.Join(out, " ")
}

func system(goos string) string {
	switch goos {
	case "darwin":
		return "macOS"
	case "linux":
		return "Linux"
	}
	return goos
}
