package config

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"time"
)

func parseDuration(s string) (time.Duration, error) {
	return time.ParseDuration(s)
}

func parseOctalMode(s string) (fs.FileMode, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0o644, nil
	}
	switch {
	case strings.HasPrefix(s, "0o"), strings.HasPrefix(s, "0O"):
		s = s[2:]
	case strings.HasPrefix(s, "0") && len(s) > 1:
		s = s[1:]
	}
	n, err := strconv.ParseUint(s, 8, 32)
	if err != nil {
		return 0, fmt.Errorf("not a valid octal mode: %w", err)
	}
	return fs.FileMode(n), nil
}

var _ = errors.Is
