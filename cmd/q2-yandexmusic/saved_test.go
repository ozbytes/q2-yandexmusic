package main

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

func TestSavedPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Yandex Music")
	s := newSaved(root, filepath.Join(filepath.Dir(root), "Audiobooks"), filepath.Join(filepath.Dir(root), "books.json"))
	base := yandex.Track{ID: "5", Title: "Song", Album: "Al", AlbumArtist: "Band", Year: 2020, Number: 7}
	disc2 := base
	disc2.Disc = 2
	noYear := base
	noYear.Year = 0
	noAlbum := base
	noAlbum.Album = ""
	noAlbumArtist := base
	noAlbumArtist.AlbumArtist = ""
	noAlbumArtist.Artists = []string{"Solo", "Other"}
	nobody := noAlbumArtist
	nobody.Artists = nil
	noNumber := base
	noNumber.Number = 0
	for _, c := range []struct {
		name string
		t    yandex.Track
		want string
	}{
		{"plain", base, filepath.Join("Band", "2020 - Al", "07 - Song [5]")},
		{"second disc", disc2, filepath.Join("Band", "2020 - Al", "2-07 - Song [5]")},
		{"no year", noYear, filepath.Join("Band", "Al", "07 - Song [5]")},
		{"no album", noAlbum, filepath.Join("Band", "07 - Song [5]")},
		{"song's artist", noAlbumArtist, filepath.Join("Solo", "2020 - Al", "07 - Song [5]")},
		{"no artist", nobody, filepath.Join("Unknown Artist", "2020 - Al", "07 - Song [5]")},
		{"no number", noNumber, filepath.Join("Band", "2020 - Al", "Song [5]")},
	} {
		got := s.place(c.t)
		if want := filepath.Join(root, c.want); got != want {
			t.Errorf("%s: place = %q, want %q", c.name, got, want)
		}
		if fi, err := os.Stat(filepath.Dir(got)); err != nil || !fi.IsDir() {
			t.Errorf("%s: folder not made: %v", c.name, err)
		}
	}
}

func TestSavedPathNames(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Yandex Music")
	s := newSaved(root, filepath.Join(filepath.Dir(root), "Audiobooks"), filepath.Join(filepath.Dir(root), "books.json"))
	long := strings.Repeat("Привет", 50) // 300 bytes
	for _, tr := range []yandex.Track{
		{ID: "1", Title: "x", AlbumArtist: "AC/DC", Album: "A"},
		{ID: "2", Title: "...", Album: "A", AlbumArtist: "B"},
		{ID: "3", Title: long, Album: long, AlbumArtist: long, Year: 1999, Number: 1},
		{ID: "4", Title: "t", Album: "Al. ", AlbumArtist: "B", Year: 2001},
		{ID: "5", Title: "../../x", Album: "..", AlbumArtist: `..\..`, Year: 2001},
		{ID: "6", Title: `a:b*c?"d<e>f|g`, Album: "...", AlbumArtist: " "},
	} {
		got := s.place(tr)
		rel, err := filepath.Rel(root, got)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Fatalf("%s: %q escapes the root", tr.ID, got)
		}
		if !strings.HasSuffix(got, "["+tr.ID+"]") {
			t.Errorf("%s: %q does not end in [id]", tr.ID, got)
		}
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			if part == "" || strings.ContainsAny(part, `\/:*?"<>|`) || strings.HasSuffix(part, ".") ||
				strings.HasSuffix(part, " ") || len(part) > 120 || !utf8.ValidString(part) {
				t.Errorf("%s: bad part %q in %q", tr.ID, part, got)
			}
		}
	}
}

func TestSavedScan(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Yandex Music")
	files := []string{"A/x/a [1].mp3", "A/b [2].flac", "A/x/c [3].mp3.part", "notes.txt", "A/no id.mp3"}
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := newSaved(root, filepath.Join(filepath.Dir(root), "Audiobooks"), filepath.Join(filepath.Dir(root), "books.json"))
	s.scan()
	if p, ok := s.path("1"); !ok || p != filepath.Join(root, "A", "x", "a [1].mp3") {
		t.Errorf("path(1) = %q, %v", p, ok)
	}
	if _, ok := s.path("2"); !ok {
		t.Error("song 2 not found")
	}
	if _, ok := s.path("3"); ok {
		t.Error("a .part file counted")
	}
	if s.songsSaved() != 2 {
		t.Errorf("count = %d, want 2", s.songsSaved())
	}
	if _, err := os.Stat(filepath.Join(root, "A", "x", "c [3].mp3.part")); !os.IsNotExist(err) {
		t.Error(".part file not removed")
	}
	for _, f := range []string{"notes.txt", "A/no id.mp3"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); err != nil {
			t.Errorf("%s was touched: %v", f, err)
		}
	}
	s.add("9", filepath.Join(root, "n [9].mp3"))
	if s.songsSaved() != 3 {
		t.Errorf("count after add = %d", s.songsSaved())
	}
	s.forget("9")
	if _, ok := s.path("9"); ok || s.songsSaved() != 2 {
		t.Error("forget did not remove the song")
	}
	// A chapter is indexed with the songs but not counted among them: the Library isn't asked to
	// update for chapters.
	s.add("901", filepath.Join(s.books, "Book (N)", "001 - One [901].mp3"))
	if _, ok := s.path("901"); !ok || s.songsSaved() != 2 {
		t.Errorf("with a chapter: songsSaved = %d", s.songsSaved())
	}
	if id, ok := songIDIn(root, filepath.Join(root, "A", "b [2].flac")); !ok || id != "2" {
		t.Errorf("songIDIn = %q, %v", id, ok)
	}
	if _, ok := songIDIn(root, filepath.Join(filepath.Dir(root), "b [2].flac")); ok {
		t.Error("songIDIn accepted a path outside the root")
	}
	// A missing folder is an empty one, not a failure.
	none := t.TempDir()
	e := newSaved(filepath.Join(none, "none"), filepath.Join(none, "Audiobooks"), filepath.Join(none, "books.json"))
	e.scan()
	if e.songsSaved() != 0 {
		t.Error("missing folder has songs")
	}
}

func TestSavedBrowse(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Yandex Music")
	for _, f := range []string{"beta/2020 - X/1 [1].mp3", "Alpha/Y/2 [2].mp3", "Alpha/loose [3].mp3",
		"Alpha/loose too [4].flac", ".hidden/Z/5 [5].mp3", "Alpha/.cache/6 [6].mp3", "Alpha/notes.txt"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
	}
	s := newSaved(root, filepath.Join(filepath.Dir(root), "Audiobooks"), filepath.Join(filepath.Dir(root), "books.json"))
	if got, want := s.artists(), []string{"Alpha", "beta"}; !reflect.DeepEqual(got, want) {
		t.Errorf("artists = %v, want %v", got, want)
	}
	albums, loose := s.albums("Alpha")
	if !reflect.DeepEqual(albums, []string{"Y"}) || loose != 2 {
		t.Errorf("albums = %v, %d", albums, loose)
	}
	if albums, loose := s.albums("nobody"); len(albums) != 0 || loose != 0 {
		t.Errorf("albums(nobody) = %v, %d", albums, loose)
	}
}

func TestSavedRefusesUnsafeID(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "Yandex Music")
	s := newSaved(root, filepath.Join(filepath.Dir(root), "Audiobooks"), filepath.Join(filepath.Dir(root), "books.json"))
	for _, id := range []string{"", "7:9", "a/b", "..", `a\b`, "x y", "é"} {
		if got := s.place(yandex.Track{ID: id, Title: "T", Album: "A", AlbumArtist: "B"}); got != "" {
			t.Errorf("place with id %q = %q, want empty", id, got)
		}
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Error("a refused song made folders")
	}
	if got := s.place(yandex.Track{ID: "a-B_9", Title: "T"}); !strings.HasSuffix(got, "[a-B_9]") {
		t.Errorf("a safe id was refused: %q", got)
	}
	if _, ok := songIDIn(root, filepath.Join(root, "x [7:9].mp3")); ok {
		t.Error("songIDIn accepted an id with a colon")
	}
}

func TestSavedAlbumsStayInside(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "Yandex Music")
	os.MkdirAll(filepath.Join(parent, "Other"), 0o755)
	os.WriteFile(filepath.Join(parent, "n [1].mp3"), []byte("x"), 0o644)
	os.MkdirAll(root, 0o755)
	s := newSaved(root, filepath.Join(filepath.Dir(root), "Audiobooks"), filepath.Join(filepath.Dir(root), "books.json"))
	for _, a := range []string{"..", ".", "a/..", ""} {
		if albums, loose := s.albums(a); len(albums) != 0 || loose != 0 {
			t.Errorf("albums(%q) = %v, %d", a, albums, loose)
		}
	}
}

// savedTree makes the saved folder with the files named (paths under the root) and reads it.
func savedTree(t *testing.T, files ...string) *saved {
	t.Helper()
	root := filepath.Join(t.TempDir(), "Yandex Music")
	os.MkdirAll(root, 0o755)
	// The card is in, as on a Q2 in use; a test machine has no card mount of its own.
	cardReady = func() bool { return true }
	t.Cleanup(func() { cardReady = q2.CardMounted })
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := newSaved(root, filepath.Join(filepath.Dir(root), "Audiobooks"), filepath.Join(filepath.Dir(root), "books.json"))
	s.scan()
	return s
}

func songIDs(songs []savedSong) string {
	var ids []string
	for _, s := range songs {
		ids = append(ids, s.ID)
	}
	return strings.Join(ids, ",")
}

func TestSavedSongLists(t *testing.T) {
	s := savedTree(t, "Band/2020 - Al/02 - Two [2].mp3", "Band/2020 - Al/01 - One [1].flac", "Band/Other/05 - Five [5].mp3",
		"Band/Loose [9].mp3", "Band/notes.txt", "Solo/03 - Three [3].mp3")
	al := s.albumSongs("Band", "2020 - Al")
	if songIDs(al) != "1,2" || al[0].Title != "01 - One" || al[0].Path != filepath.Join(s.root, "Band", "2020 - Al", "01 - One [1].flac") {
		t.Fatalf("album songs %+v", al)
	}
	if loose := s.artistLoose("Band"); songIDs(loose) != "9" || loose[0].Title != "Loose" {
		t.Fatalf("loose %+v", loose)
	}
	ids := s.artistIDs("Band")
	sort.Strings(ids)
	if strings.Join(ids, ",") != "1,2,5,9" {
		t.Fatalf("artist ids %v", ids)
	}
	if got := strings.Join(s.albumIDs("Band", "Other"), ","); got != "5" {
		t.Fatalf("album ids %s", got)
	}
	for _, bad := range [][2]string{{"..", "x"}, {"Band", ".."}, {"a/b", "x"}, {"Band", "a/b"}, {"", ""}, {".", "."}} {
		if got := s.albumSongs(bad[0], bad[1]); len(got) != 0 {
			t.Errorf("albumSongs(%q, %q) = %+v", bad[0], bad[1], got)
		}
	}
	if len(s.artistIDs("a/b")) != 0 || len(s.artistIDs("..")) != 0 || len(s.artistLoose("..")) != 0 {
		t.Error("an artist that isn't a plain folder name lists songs")
	}
}

func TestRemoveSongs(t *testing.T) {
	s := savedTree(t, "Band/Al/01 - One [1].mp3", "Band/Al/02 - Two [2].mp3", "Band/Al/03 - Three [3].mp3")
	album := filepath.Join(s.root, "Band", "Al")
	paths, _ := s.remove([]string{"1", "2"})
	if len(paths) != 2 || exists(filepath.Join(album, "01 - One [1].mp3")) || exists(filepath.Join(album, "02 - Two [2].mp3")) {
		t.Fatalf("removed %v", paths)
	}
	if _, ok := s.path("1"); ok {
		t.Fatal("a removed song is still in the index")
	}
	if !exists(filepath.Join(album, "03 - Three [3].mp3")) {
		t.Fatal("the song not removed is gone")
	}
	s.remove([]string{"3"})
	if exists(album) || exists(filepath.Join(s.root, "Band")) {
		t.Fatal("the empty album and artist folders stayed")
	}
	if !exists(s.root) {
		t.Fatal("the saved folder itself was removed")
	}
}

// A folder that still holds something, here a picture the user put there, stays.
func TestRemoveKeepsFoldersInUse(t *testing.T) {
	s := savedTree(t, "Band/Al/01 - One [1].mp3", "Band/Al/cover.jpg")
	s.remove([]string{"1"})
	if !exists(filepath.Join(s.root, "Band", "Al", "cover.jpg")) {
		t.Fatal("the user's picture was removed with the song")
	}
}

// Only songs the index holds are removed: never a path, and never a file outside the folder.
func TestRemoveOnlySavedSongs(t *testing.T) {
	s := savedTree(t, "Band/Al/01 - One [1].mp3")
	outside := filepath.Join(filepath.Dir(s.root), "x [5].mp3")
	os.WriteFile(outside, []byte("x"), 0o644)
	if paths, _ := s.remove([]string{"99", "../x", "", "5"}); len(paths) != 0 {
		t.Fatalf("removed %v", paths)
	}
	if !exists(outside) || !exists(filepath.Join(s.root, "Band", "Al", "01 - One [1].mp3")) {
		t.Fatal("a file that wasn't asked for is gone")
	}
	// A song whose file is already gone counts as removed, and is forgotten.
	os.Remove(filepath.Join(s.root, "Band", "Al", "01 - One [1].mp3"))
	s.remove([]string{"1"})
	if _, ok := s.path("1"); ok {
		t.Fatal("a song whose file was gone is still in the index")
	}
}

// The pages that tick songs list a song only where the index has it, so the file a tick shows is
// the file that goes: a copy of a saved song the user put elsewhere in the folder is not offered.
func TestTickTargetsTheFileShown(t *testing.T) {
	s := savedTree(t, "Band/Al/01 - X [5].mp3", "Favs/01 - X [5].mp3")
	indexed, _ := s.path("5")
	shown := append(s.albumSongs("Band", "Al"), s.artistLoose("Favs")...)
	if len(shown) != 1 || shown[0].Path != indexed {
		t.Fatalf("shown %+v, the index has %s", shown, indexed)
	}
	if ids := append(s.artistIDs("Band"), s.artistIDs("Favs")...); len(ids) != 1 {
		t.Fatalf("ids %v", ids)
	}
	paths, _ := s.remove([]string{"5"})
	if len(paths) != 1 || paths[0] != indexed || exists(indexed) {
		t.Fatalf("removed %v", paths)
	}
}

// An index entry that doesn't name that song's own file removes nothing.
func TestRemoveChecksTheFile(t *testing.T) {
	s := savedTree(t, "Band/Al/01 - X [5].mp3")
	file := filepath.Join(s.root, "Band", "Al", "01 - X [5].mp3")
	s.add("7", file)                                             // the wrong id for that file
	s.add("8", filepath.Join(s.root, "Band", "Al"))              // a folder
	s.add("9", filepath.Join(filepath.Dir(s.root), "x [9].mp3")) // outside the saved folder
	os.WriteFile(filepath.Join(filepath.Dir(s.root), "x [9].mp3"), []byte("x"), 0o644)
	if paths, _ := s.remove([]string{"7", "8", "9"}); len(paths) != 0 {
		t.Fatalf("removed %v", paths)
	}
	if !exists(file) || !exists(filepath.Join(filepath.Dir(s.root), "x [9].mp3")) {
		t.Fatal("a file was removed through a wrong index entry")
	}
}

// With the card away nothing counts as deleted: the songs are still on it when it comes back.
func TestRemoveWaitsForCard(t *testing.T) {
	s := savedTree(t, "Band/Al/01 - X [5].mp3")
	cardReady = func() bool { return false }
	paths, done := s.remove([]string{"5"})
	if done || len(paths) != 0 {
		t.Fatalf("removed %v, done %v, with the card away", paths, done)
	}
	if _, ok := s.path("5"); !ok {
		t.Fatal("the song was forgotten though it is still on the card")
	}
	cardReady = func() bool { return true }
	root := s.root
	os.Rename(root, root+".away") // the folder gone as with the card unmounted under the app
	if paths, done = s.remove([]string{"5"}); done || len(paths) != 0 {
		t.Fatalf("removed %v, done %v, with the folder gone", paths, done)
	}
	os.Rename(root+".away", root)
	if paths, done = s.remove([]string{"5"}); !done || len(paths) != 1 {
		t.Fatalf("with the card back: %v, done %v", paths, done)
	}
}
