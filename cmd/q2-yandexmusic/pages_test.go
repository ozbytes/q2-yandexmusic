package main

import (
	"os"
	"strings"
	"testing"
)

// signedInMenu is the menu's shape signed in, with nothing playing.
const signedInMenu = "search  Search Yandex Music | action wave My Wave | list wavesettings My Wave Settings | list tracks Liked Songs | list playlists Playlists | " +
	"list albums Albums | list artists Artists | list tracks Chart | list books Books | list downloads Downloads | list saved Saved Songs | " +
	"list settings Settings | action stop Stop Yandex Music"

func TestMenuSignedInStage4(t *testing.T) {
	r := streamRig(t, nil)
	_, _, rows := ask(t, r.sock, "menu")
	if shape(rows) != signedInMenu || rows[3][4] != "liked" || rows[7][4] != "chart" {
		t.Fatalf("%s", shape(rows))
	}
}

func TestSettingsPage(t *testing.T) {
	r := streamRig(t, nil)
	_, _, rows := ask(t, r.sock, "settings")
	if shape(rows) != "info  Test User | action quality Quality: Lossless (FLAC) | action language Language: English | action signout Sign Out" {
		t.Fatalf("%s", shape(rows))
	}
}

func TestLikedSongsPage(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.liked, f.disliked = map[string]bool{"1": true}, map[string]bool{} })
	r := streamRig(t, f)
	_, _, rows := ask(t, r.sock, "tracks", "liked")
	if shape(rows) != "action play Play All | action save Download All | action play Song 1" || rows[0][4] != "##liked" ||
		rows[1][4] != "##liked" || rows[2][4] != "0#1#liked" || rows[2][5] != "save" ||
		rows[2][3] != "Artist · Album" {
		t.Fatalf("%s %q", shape(rows), rows)
	}
}

func TestUnavailableSong(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.unavailable = map[string]bool{"2": true} })
	r := streamRig(t, f)
	_, _, rows := ask(t, r.sock, "tracks", "album:100")
	if rows[3][0] != "info" || rows[3][2] != "Song 2" || rows[3][3] != "Not available" || rows[3][5] != "" || rows[4][0] != "action" {
		t.Fatalf("%s", shape(rows))
	}
}

func TestPlaylistsPage(t *testing.T) {
	r := streamRig(t, nil)
	_, _, rows := ask(t, r.sock, "playlists")
	if shape(rows) != "list tracks Премьера | list tracks Mine | list tracks Theirs" ||
		rows[0][4] != "playlist:692:21" || rows[1][4] != "playlist:7:3" || rows[2][4] != "playlist:9:5" || rows[2][3] != "3 songs" {
		t.Fatalf("%s %q", shape(rows), rows)
	}
	_, _, songs := ask(t, r.sock, "tracks", "playlist:9:5")
	if shape(songs) != "action play Play All | action save Download All | action play Song 1 | action play Song 2 | action play Song 3" {
		t.Fatalf("%s", shape(songs))
	}
}

func TestAlbumsPage(t *testing.T) {
	r := streamRig(t, nil)
	_, _, rows := ask(t, r.sock, "albums")
	if shape(rows) != "list tracks Album" || rows[0][4] != "album:100" || rows[0][3] != "Artist · 2024" {
		t.Fatalf("%s %q", shape(rows), rows)
	}
}

func TestArtistsPage(t *testing.T) {
	r := streamRig(t, nil)
	_, _, rows := ask(t, r.sock, "artists")
	if shape(rows) != "list artist Artist" || rows[0][4] != "3" {
		t.Fatalf("%s %q", shape(rows), rows)
	}
	_, _, rows = ask(t, r.sock, "artist", "3")
	if shape(rows) != "list tracks Top Songs | list tracks Album" || rows[0][4] != "artist:3" || rows[1][4] != "album:100" {
		t.Fatalf("%s %q", shape(rows), rows)
	}
}

func TestChartPage(t *testing.T) {
	r := streamRig(t, nil)
	_, msg, rows := ask(t, r.sock, "tracks", "chart")
	if len(rows) != 50 || msg != "pages" || rows[1][2] != "Download All" || rows[2][2] != "Song 1" {
		t.Fatalf("%d rows, message %q", len(rows), msg)
	}
	// 102 rows in all (Play All, Download All and 100 songs): the last page is the last two.
	_, _, last := ask(t, r.sock, "tracks", "chart", "100")
	if len(last) != 2 || last[1][2] != "Song 100" {
		t.Fatalf("%s", shape(last))
	}
}

// A big playlist opens: its first 1,000 songs, Play All before them.
func TestBigPlaylist(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.playlistSize = 1500 })
	r := streamRig(t, f)
	_, msg, rows := ask(t, r.sock, "tracks", "playlist:9:5")
	if msg != "pages" || len(rows) != 50 {
		t.Fatalf("message %q, %d rows", msg, len(rows))
	}
	if _, _, last := ask(t, r.sock, "tracks", "playlist:9:5", "1001"); len(last) != 1 || last[0][2] != "Song 1000" {
		t.Fatalf("%s", shape(last))
	}
}

func TestQ2appSearch(t *testing.T) {
	b, err := os.ReadFile("../../contrib/shanlingq2/q2app")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "\nsearch=Search Yandex Music\n") {
		t.Fatalf("q2app %q", b)
	}
}
