//go:build !linux

package q2

import "math"

// FreeBytes always answers a large number off Linux, where the app is only built for tests and the
// "card" is a test folder.
func FreeBytes(path string) (int64, error) { return math.MaxInt64, nil }
