package main

import (
	"strings"
	"testing"
	"time"
)

func TestPlayFromSong(t *testing.T) {
	r := streamRig(t, nil)
	ask(t, r.sock, "tracks", "album:100") // the page, as the Q2 shows it first
	if _, msg, _ := ask(t, r.sock, "play", "1#2#album:100"); msg != "Playing" {
		t.Fatalf("msg %q", msg)
	}
	waitFor(t, "songs 2 and 3", func() bool { return r.hasSong("001 - Song 2 [2]") && r.hasSong("002 - Song 3 [3]") })
}

func TestPlayAll(t *testing.T) {
	r := streamRig(t, nil)
	ask(t, r.sock, "play", "##chart")
	waitFor(t, "the chart's first song", func() bool { return r.hasSong("001 - Song 1 [1]") })
}

// A list's session ends with its last song: nothing more is asked of Yandex.
func TestListEnds(t *testing.T) {
	r := streamRig(t, nil)
	ask(t, r.sock, "play", "##playlist:7:3") // two songs
	waitFor(t, "both songs", func() bool { return len(r.songs()) == 2 })
	time.Sleep(300 * time.Millisecond)
	if n := r.f.fileInfoCount(); n != 2 || len(r.songs()) != 2 {
		t.Fatalf("%d songs asked for, %d files", n, len(r.songs()))
	}
}

// Playing a list ends My Wave's reporting, and the menu stops showing it as playing.
func TestPlayStopsWave(t *testing.T) {
	r := streamRig(t, nil)
	ask(t, r.sock, "wave")
	waitFor(t, "My Wave playing", func() bool { return r.d.waveActive() })
	ask(t, r.sock, "play", "##chart")
	waitFor(t, "My Wave no longer playing", func() bool { return !r.d.waveActive() })
	if _, _, rows := ask(t, r.sock, "menu"); rows[1][3] != "" {
		t.Fatalf("My Wave row %q", rows[1])
	}
}

// The list changed between the page and the press: the song pressed still plays first.
func TestPlayAfterRefetch(t *testing.T) {
	keepFor = 0
	defer func() { keepFor = 2 * time.Minute }()
	r := streamRig(t, nil)
	ask(t, r.sock, "tracks", "album:100") // Song 1, 2, 3
	r.f.set(func(f *fakeYandex) { f.topSong = 9 })
	ask(t, r.sock, "play", "1#2#album:100") // "Song 2", now third
	waitFor(t, "song 2 first", func() bool { return r.hasSong("001 - Song 2 [2]") })
}

// This Song works for a list's song, and can like it.
func TestSongPageForList(t *testing.T) {
	r := streamRig(t, nil)
	ask(t, r.sock, "play", "##chart")
	r.play(t, 0)
	_, _, rows := ask(t, r.sock, "song")
	if rows[0][2] != "Song 1" || rows[1][1] != "like" {
		t.Fatalf("%s", shape(rows))
	}
	if _, msg, _ := ask(t, r.sock, "like", "1"); msg != "Liked" || !r.f.isLiked("1") {
		t.Fatalf("msg %q", msg)
	}
}

// Pressing a song while its list is still loading says so, not "refresh" (Q2 Pod shows an action's
// message as its toast).
func TestPlayWhileLoading(t *testing.T) {
	answerIn = 100 * time.Millisecond
	defer func() { answerIn = 8 * time.Second }()
	f := newFakeYandex(t)
	gate := make(chan struct{})
	defer close(gate)
	f.set(func(f *fakeYandex) { f.listHold = gate })
	r := streamRig(t, f)
	status, msg, _ := ask(t, r.sock, "play", "##chart")
	if status == "ok" || msg == "refresh" || msg != "Still loading. Try again in a moment" {
		t.Fatalf("status %s message %q", status, msg)
	}
}

// A search for text with '#' in it ("C#") plays that search's songs.
func TestPlayHashInSearch(t *testing.T) {
	r := streamRig(t, nil)
	ask(t, r.sock, "play", "1#2#search:track:C#")
	waitFor(t, "song 2 first", func() bool { return r.hasSong("001 - Song 2 [2]") })
	r.f.mu.Lock()
	got := strings.Join(r.f.searches, ",")
	r.f.mu.Unlock()
	if !strings.Contains(got, "C#|track") {
		t.Fatalf("searches %q", got)
	}
}
