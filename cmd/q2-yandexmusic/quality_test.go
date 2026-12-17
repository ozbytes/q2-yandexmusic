package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestQualityDefaults(t *testing.T) {
	dir := t.TempDir()
	if readQuality(dir, true) != "lossless" || readQuality(dir, false) != "high" {
		t.Fatal("defaults")
	}
	os.WriteFile(filepath.Join(dir, "quality"), []byte("best\n"), 0o644)
	if readQuality(dir, true) != "lossless" {
		t.Fatal("an unknown value is not the default")
	}
}

func TestQualityFile(t *testing.T) {
	dir := t.TempDir()
	if err := writeQuality(dir, "normal"); err != nil {
		t.Fatal(err)
	}
	if readQuality(dir, true) != "normal" || apiQuality("normal") != "nq" || apiQuality("high") != "hq" ||
		apiQuality("lossless") != "lossless" {
		t.Fatal("round trip")
	}
}

func TestNextQuality(t *testing.T) {
	if nextQuality("lossless") != "high" || nextQuality("high") != "normal" || nextQuality("normal") != "lossless" {
		t.Fatal("cycle")
	}
}
