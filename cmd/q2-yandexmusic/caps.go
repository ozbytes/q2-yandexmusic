package main

import (
	"os"
	"strings"
)

// capsFile is where Q2 Pod lists the card app features it has, as words on one line (q2-pod's
// docs/internals.md, "Card apps"). It is written at each scan of the card apps.
var capsFile = "/tmp/q2-addon.caps"

// hasCap is whether Q2 Pod lists word as a feature it has. The file is read on each call: it is a
// few hundred bytes in memory, and a firmware update changes it while the app runs.
func hasCap(word string) bool {
	b, err := os.ReadFile(capsFile)
	if err != nil || word == "" {
		return false
	}
	for _, w := range strings.Fields(string(b)) {
		if w == word {
			return true
		}
	}
	return false
}
