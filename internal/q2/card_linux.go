package q2

import (
	"path/filepath"
	"syscall"
)

// CardMounted reports whether the card is mounted: its mount point is on another device than its
// parent. While USB storage has it, /mnt/mmc is the root file system's own empty directory.
func CardMounted() bool {
	var a, b syscall.Stat_t
	if syscall.Stat(Card, &a) != nil || syscall.Stat(filepath.Dir(Card), &b) != nil {
		return false
	}
	return a.Dev != b.Dev
}
