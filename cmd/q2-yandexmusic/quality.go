package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
)

// Qualities, as the setting file names them: lossless (FLAC, with Plus), high (MP3 320) or
// normal. Without Plus, Yandex answers a lossless request with MP3 320.
var qualities = []string{"lossless", "high", "normal"}

// readQuality is the quality saved in dir/quality: lossless with Plus and high without when the
// file is missing or names none of them.
func readQuality(dir string, hasPlus bool) string {
	b, _ := os.ReadFile(filepath.Join(dir, "quality"))
	q := strings.TrimSpace(string(b))
	for _, v := range qualities {
		if q == v {
			return q
		}
	}
	if hasPlus {
		return "lossless"
	}
	return "high"
}

func writeQuality(dir, q string) error {
	return q2.WriteFile(filepath.Join(dir, "quality"), []byte(q+"\n"))
}

// apiQuality is the quality as get-file-info names it.
func apiQuality(q string) string {
	switch q {
	case "high":
		return "hq"
	case "normal":
		return "nq"
	}
	return "lossless"
}

// nextQuality is the choice after q, as the menu's Quality row cycles them.
func nextQuality(q string) string {
	for i, v := range qualities {
		if v == q {
			return qualities[(i+1)%len(qualities)]
		}
	}
	return qualities[0]
}
