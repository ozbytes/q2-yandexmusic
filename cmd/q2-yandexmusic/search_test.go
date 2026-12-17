package main

import (
	"strings"
	"testing"
)

func TestSearchPage(t *testing.T) {
	r := streamRig(t, nil)
	_, _, rows := ask(t, r.sock, "search", "kino")
	want := "list artist КИНО | list found Songs (12) | list found Artists (1) | list found Albums (1)"
	if shape(rows) != want || rows[0][4] != "3" || rows[1][4] != "track:kino" || rows[3][4] != "album:kino" {
		t.Fatalf("%s %q", shape(rows), rows)
	}
}

func TestFoundTracks(t *testing.T) {
	r := streamRig(t, nil)
	_, _, rows := ask(t, r.sock, "found", "track:kino")
	if shape(rows) != "action play Play All | action save Download All | action play Song 1 | action play Song 2 | action play Song 3" ||
		rows[0][4] != "##search:track:kino" {
		t.Fatalf("%s %q", shape(rows), rows)
	}
	_, _, albums := ask(t, r.sock, "found", "album:kino")
	if shape(albums) != "list tracks Album" || albums[0][4] != "album:100" {
		t.Fatalf("%s", shape(albums))
	}
}

// The keyboard's text reaches Yandex as typed, Cyrillic, tabs and percent signs included (Q2SPOT/1
// escapes them on the way).
func TestSearchEscapes(t *testing.T) {
	r := streamRig(t, nil)
	ask(t, r.sock, "search", "рок%09%25")
	r.f.mu.Lock()
	got := strings.Join(r.f.searches, ",")
	r.f.mu.Unlock()
	if got != "рок\t%|all" {
		t.Fatalf("searches %q", got)
	}
}

func TestSearchEmpty(t *testing.T) {
	r := streamRig(t, nil)
	if _, _, rows := ask(t, r.sock, "search", "nothing"); shape(rows) != "info  Nothing found" {
		t.Fatalf("%s", shape(rows))
	}
}
