package kilo

import (
	"strconv"
	"strings"
	"time"
)

const maxAttempts = 3

func retryable(status int) bool {
	switch status {
	case 429, 500, 502, 503, 504:
		return true
	default:
		return false
	}
}

func backoff(attempt int) time.Duration {
	shift := attempt
	if shift > 3 {
		shift = 3
	}
	millis := 300 * (1 << shift)
	if millis > 2400 {
		millis = 2400
	}
	return time.Duration(millis) * time.Millisecond
}

func retryAfter(value string) (time.Duration, bool) {
	if value == "" {
		return 0, false
	}
	seconds, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || seconds <= 0 {
		return 0, false
	}
	if seconds > 10 {
		seconds = 10
	}
	return time.Duration(seconds) * time.Second, true
}
