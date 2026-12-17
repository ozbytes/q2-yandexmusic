package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// bookTree makes the Audiobooks folder with the files named (paths under it) and reads it. The
// songs' folder and books.json sit beside it in the same temporary folder.
func bookTree(t *testing.T, files ...string) *saved {
	t.Helper()
	parent := t.TempDir()
	books := filepath.Join(parent, "Audiobooks")
	os.MkdirAll(books, 0o755)
	// The card is in, as on a Q2 in use; a test machine has no card mount of its own.
	cardReady = func() bool { return true }
	t.Cleanup(func() { cardReady = q2.CardMounted })
	for _, f := range files {
		p := filepath.Join(books, filepath.FromSlash(f))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := newSaved(filepath.Join(parent, "Yandex Music"), books, filepath.Join(parent, "books.json"))
	s.scan()
	return s
}

// Only the app's own chapter files are indexed: the user's files under Audiobooks are left alone.
func TestBookScanIgnoresOthers(t *testing.T) {
	s := bookTree(t,
		"Book (N)/001 - One [11].mp3", "Book (N)/002 - Two [12].mp3",
		"Mine/01.mp3", "Mine/Title [dQw4w9WgXcQ].mp3", "Mine/book.m4b", "Mine/x.part",
		"Book (N)/003 - Three [13].mp3.part", "loose [14].mp3", "Deep/In/001 - A [15].mp3")
	if p, ok := s.path("11"); !ok || p != filepath.Join(s.books, "Book (N)", "001 - One [11].mp3") {
		t.Errorf("path(11) = %q, %v", p, ok)
	}
	if _, ok := s.path("12"); !ok {
		t.Error("chapter 12 not found")
	}
	for _, id := range []string{"13", "14", "15", "dQw4w9WgXcQ"} {
		if p, ok := s.path(id); ok {
			t.Errorf("%s indexed at %s", id, p)
		}
	}
	want := []savedBook{{Dir: "Book (N)", IDs: []string{"11", "12"}}}
	if got := s.savedBooks(); !reflect.DeepEqual(got, want) {
		t.Errorf("savedBooks = %+v, want %+v", got, want)
	}
	if !exists(filepath.Join(s.books, "Mine", "x.part")) {
		t.Error("the user's own .part file was removed")
	}
	if exists(filepath.Join(s.books, "Book (N)", "003 - Three [13].mp3.part")) {
		t.Error("a cut-off chapter's .part file stayed")
	}
	for _, f := range []string{"Mine/01.mp3", "Mine/Title [dQw4w9WgXcQ].mp3", "Mine/book.m4b", "loose [14].mp3", "Deep/In/001 - A [15].mp3"} {
		if !exists(filepath.Join(s.books, filepath.FromSlash(f))) {
			t.Errorf("%s was touched", f)
		}
	}
	chs := s.bookChapters("Book (N)")
	if len(chs) != 2 || chs[0].ID != "11" || chs[0].Title != "001 - One" || chs[1].ID != "12" {
		t.Errorf("bookChapters = %+v", chs)
	}
	for _, bad := range []string{"..", ".", "", "Deep/In", "Mine"} {
		if got := s.bookChapters(bad); len(got) != 0 {
			t.Errorf("bookChapters(%q) = %+v", bad, got)
		}
	}
}

// hasBooks answers from the index: a chapter of the app's counts, the user's own files don't, and
// the card isn't read again.
func TestHasBooks(t *testing.T) {
	if s := bookTree(t, "Mine/01.mp3", "Deep/In/001 - A [15].mp3"); s.hasBooks() {
		t.Error("the user's own files count as books")
	}
	s := bookTree(t, "Book (N)/001 - One [11].mp3")
	if !s.hasBooks() {
		t.Error("a saved chapter doesn't count")
	}
	os.RemoveAll(s.books) // the index is not read from the card again
	if !s.hasBooks() {
		t.Error("hasBooks read the card")
	}
	s.forget("11")
	if s.hasBooks() {
		t.Error("a forgotten chapter still counts")
	}
}

// The saved books, their chapter counts and hasBooks all come from the index, without reading the
// card, and agree: an index entry that isn't the app's chapter file for its id counts nowhere.
func TestSavedBooksFromIndex(t *testing.T) {
	s := bookTree(t, "b (N)/002 - Two [12].mp3", "b (N)/001 - One [11].mp3", "A/001 - X [21].mp3", "Mine/01.mp3")
	if got := s.bookDir(yandex.Book{ID: "1", Title: "b", Chapters: []yandex.Track{{ID: "11"}}}); got != "b (N)" {
		t.Fatalf("bookDir = %q", got)
	}
	s.add("7", filepath.Join(s.books, "b (N)", "001 - One [11].mp3")) // the wrong id for that file
	s.add("8", filepath.Join(s.books, "Mine", "01.mp3"))              // not named as a chapter
	if err := os.RemoveAll(s.books); err != nil {                     // the card isn't read again
		t.Fatal(err)
	}
	want := []savedBook{{Dir: "A", IDs: []string{"21"}}, {Dir: "b (N)", IDs: []string{"11", "12"}}}
	if got := s.savedBooks(); !reflect.DeepEqual(got, want) {
		t.Errorf("savedBooks = %+v, want %+v", got, want)
	}
	if got := s.chapterCounts()["1"]; got != 2 {
		t.Errorf("chapterCounts()[1] = %d, want 2", got)
	}
	if !s.hasBooks() {
		t.Error("hasBooks is false")
	}
}

func TestChapterTitle(t *testing.T) {
	for _, c := range [][3]string{
		{"Автор. «Книга»", "Автор. «Книга». Часть 1", "Часть 1"},
		{"Book", "Book - Chapter 2", "Chapter 2"},
		{"Book", "Book", "Book"},
		{"Book", "Intro", "Intro"},
		{"Book", "Book: Part 3", "Part 3"},
		{"Book", "Book — Part 4", "Part 4"},
		{"Book", "Bookends", "Bookends"},
	} {
		if got := chapterTitle(c[0], c[1]); got != c[2] {
			t.Errorf("chapterTitle(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestChapterPlace(t *testing.T) {
	s := bookTree(t)
	got := s.chapterPlace("Book (N)", yandex.Track{ID: "11", Number: 7, Title: "Book. Part 7"}, "Book")
	if want := filepath.Join("Audiobooks", "Book (N)", "007 - Part 7 [11]"); !strings.HasSuffix(got, want) {
		t.Errorf("chapterPlace = %q, want it to end %q", got, want)
	}
	if fi, err := os.Stat(filepath.Join(s.books, "Book (N)")); err != nil || !fi.IsDir() {
		t.Errorf("the book's folder was not made: %v", err)
	}
	for _, c := range []struct {
		dir string
		t   yandex.Track
	}{
		{"Other", yandex.Track{ID: "ab", Number: 1, Title: "T"}},
		{"Other", yandex.Track{ID: "", Number: 1, Title: "T"}},
		{"Other", yandex.Track{ID: "12", Number: 0, Title: "T"}},
		{"..", yandex.Track{ID: "12", Number: 1, Title: "T"}},
		{"a/b", yandex.Track{ID: "12", Number: 1, Title: "T"}},
	} {
		if got := s.chapterPlace(c.dir, c.t, "Book"); got != "" {
			t.Errorf("chapterPlace(%q, %+v) = %q, want empty", c.dir, c.t, got)
		}
	}
	for _, d := range []string{"Other", "a"} {
		if exists(filepath.Join(s.books, d)) {
			t.Errorf("a refused chapter made the folder %s", d)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(s.books)); len(entries) != 1 {
		t.Errorf("a refused chapter made something beside the books folder: %v", entries)
	}
}

// The longest names a book can get still leave its chapters' full paths under 256 bytes.
func TestChapterPathFits(t *testing.T) {
	s := bookTree(t)
	title := strings.Repeat("Ж", 200)
	b := yandex.Book{ID: "24151605", Title: title, Narrators: []string{strings.Repeat("Щ", 60)}}
	dir := s.bookDir(b)
	ch := yandex.Track{ID: "109114177", Number: 1, Title: title + ". " + strings.Repeat("Я", 200)}
	name := filepath.Base(s.chapterPlace(dir, ch, title)) + ".mp3"
	full := "/mnt/mmc/Audiobooks/" + dir + " [24151605]" + "/" + name
	if len(full) >= 256 {
		t.Errorf("path is %d bytes: %s", len(full), full)
	}
	if id, ok := chapterID(name); !ok || id != "109114177" {
		t.Errorf("chapterID(%q) = %q, %v", name, id, ok)
	}
	if !utf8.ValidString(dir) || !utf8.ValidString(name) {
		t.Errorf("a name was cut inside a character: %q, %q", dir, name)
	}
}

func TestBookDirKeepsBooksApart(t *testing.T) {
	s := bookTree(t, "U (N)/mine.mp3")
	a := yandex.Book{ID: "1", Title: "T", Narrators: []string{"N"}, Chapters: []yandex.Track{{ID: "11", Number: 1}}}
	b := yandex.Book{ID: "2", Title: "T", Narrators: []string{"N"}, Chapters: []yandex.Track{{ID: "21", Number: 1}}}
	if got := s.bookDir(a); got != "T (N)" {
		t.Errorf("bookDir(a) = %q", got)
	}
	if got := s.bookDir(b); got != "T (N) [2]" {
		t.Errorf("bookDir(b) = %q", got)
	}
	if got := s.bookDir(a); got != "T (N)" {
		t.Errorf("bookDir(a) again = %q", got)
	}
	// The shelf is kept in books.json, so the app answers the same after it starts again.
	fresh := newSaved(s.root, s.books, s.shelfFile)
	fresh.scan()
	if got := fresh.bookDir(a); got != "T (N)" {
		t.Errorf("after a restart bookDir(a) = %q", got)
	}
	if got := fresh.bookDir(b); got != "T (N) [2]" {
		t.Errorf("after a restart bookDir(b) = %q", got)
	}
	// Without books.json, the folder that holds a's chapter is still a's.
	ch := s.chapterPlace("T (N)", yandex.Track{ID: "11", Number: 1, Title: "One"}, "T") + ".mp3"
	os.WriteFile(ch, []byte("x"), 0o644)
	os.Remove(s.shelfFile)
	lost := newSaved(s.root, s.books, s.shelfFile)
	lost.scan()
	if got := lost.bookDir(a); got != "T (N)" {
		t.Errorf("without books.json bookDir(a) = %q", got)
	}
	if got := lost.chapterCounts()["1"]; got != 1 {
		t.Errorf("chapterCounts()[1] = %d, want 1", got)
	}
	if got := lost.chapterCounts()["2"]; got != 0 {
		t.Errorf("chapterCounts()[2] = %d, want 0", got)
	}
	// A folder of the user's own that holds anything is never shared with a book.
	if got := s.bookDir(yandex.Book{ID: "3", Title: "U", Narrators: []string{"N"}}); got != "U (N) [3]" {
		t.Errorf("bookDir over the user's folder = %q", got)
	}
	if got := s.bookDir(yandex.Book{ID: "4", Title: "V"}); got != "V" {
		t.Errorf("bookDir with no narrator = %q", got)
	}
	// The card ignores case, so a name differing from another book's only by case is taken too.
	if got := s.bookDir(yandex.Book{ID: "5", Title: "t", Narrators: []string{"n"}}); got != "t (n) [5]" {
		t.Errorf("bookDir differing only by case = %q", got)
	}
	// A book id that can't keep folders apart is refused.
	for _, id := range []string{"", "a/b", "x"} {
		if got := s.bookDir(yandex.Book{ID: id, Title: "W"}); got != "" {
			t.Errorf("bookDir with id %q = %q, want empty", id, got)
		}
	}
	// bookDir makes no folder.
	for _, d := range []string{"T (N) [2]", "V"} {
		if exists(filepath.Join(s.books, d)) {
			t.Errorf("bookDir made %s", d)
		}
	}
}

func TestRemoveChapters(t *testing.T) {
	s := bookTree(t, "Book (N)/001 - One [11].mp3", "Book (N)/002 - Two [12].mp3", "Book (N)/notes.txt", "Other (N)/001 - A [21].mp3")
	book := filepath.Join(s.books, "Book (N)")
	paths, done := s.remove([]string{"11", "21"})
	if !done || len(paths) != 2 || exists(filepath.Join(book, "001 - One [11].mp3")) || exists(filepath.Join(s.books, "Other (N)", "001 - A [21].mp3")) {
		t.Fatalf("removed %v, done %v", paths, done)
	}
	if _, ok := s.path("11"); ok {
		t.Error("a removed chapter is still in the index")
	}
	if exists(filepath.Join(s.books, "Other (N)")) {
		t.Error("the empty book folder stayed")
	}
	if !exists(book) || !exists(s.books) {
		t.Fatal("a folder still in use was removed")
	}
	if paths, _ := s.remove([]string{"12"}); len(paths) != 1 || paths[0] != filepath.Join(book, "002 - Two [12].mp3") {
		t.Errorf("removed %v", paths)
	}
	if exists(filepath.Join(book, "002 - Two [12].mp3")) {
		t.Error("chapter 12 is still on the card")
	}
	if !exists(filepath.Join(book, "notes.txt")) {
		t.Error("the user's notes were removed with the book")
	}

	solo := bookTree(t, "Solo (N)/001 - A [31].mp3")
	if paths, done := solo.remove([]string{"31"}); !done || len(paths) != 1 {
		t.Fatalf("removed %v, done %v", paths, done)
	}
	if exists(filepath.Join(solo.books, "Solo (N)")) || !exists(solo.books) {
		t.Error("the empty book folder stayed, or the Audiobooks folder went")
	}
}

// A chapter's index entry that doesn't name its own file removes nothing.
func TestRemoveChecksTheChapter(t *testing.T) {
	s := bookTree(t, "Book (N)/001 - One [11].mp3", "Book (N)/mine [12].mp3", "Deep/In/001 - A [13].mp3")
	file := filepath.Join(s.books, "Book (N)", "001 - One [11].mp3")
	s.add("7", file)                                                      // the wrong id for that file
	s.add("12", filepath.Join(s.books, "Book (N)", "mine [12].mp3"))      // not named as a chapter
	s.add("13", filepath.Join(s.books, "Deep", "In", "001 - A [13].mp3")) // too deep
	s.add("8", filepath.Join(s.books, "001 - B [8].mp3"))                 // not in a book's folder
	os.WriteFile(filepath.Join(s.books, "001 - B [8].mp3"), []byte("x"), 0o644)
	if paths, _ := s.remove([]string{"7", "12", "13", "8"}); len(paths) != 0 {
		t.Fatalf("removed %v", paths)
	}
	for _, f := range []string{"Book (N)/001 - One [11].mp3", "Book (N)/mine [12].mp3", "Deep/In/001 - A [13].mp3", "001 - B [8].mp3"} {
		if !exists(filepath.Join(s.books, filepath.FromSlash(f))) {
			t.Errorf("%s was removed through a wrong index entry", f)
		}
	}
}

// With one folder away, the other's files are still removed, and the rest wait.
func TestRemoveWithOneFolderAway(t *testing.T) {
	s := bookTree(t, "Book (N)/001 - One [11].mp3")
	song := filepath.Join(s.root, "Band", "Al", "01 - X [5].mp3")
	os.MkdirAll(filepath.Dir(song), 0o755)
	os.WriteFile(song, []byte("x"), 0o644)
	s.scan()
	os.Rename(s.books, s.books+".away")
	paths, done := s.remove([]string{"11", "5"})
	if done || len(paths) != 1 || paths[0] != song {
		t.Fatalf("removed %v, done %v", paths, done)
	}
	if _, ok := s.path("11"); !ok {
		t.Fatal("the chapter was forgotten though its folder is only away")
	}
	os.Rename(s.books+".away", s.books)
	if paths, done = s.remove([]string{"11"}); !done || len(paths) != 1 {
		t.Fatalf("with the folder back: %v, done %v", paths, done)
	}
}

func TestPlaceLabel(t *testing.T) {
	s := bookTree(t, "Book (N)/001 - One [11].mp3")
	if got := s.label(filepath.Join(s.books, "Book (N)", "001 - One [11].mp3")); got != "Book (N)" {
		t.Errorf("label of a chapter = %q", got)
	}
	if got := s.label(filepath.Join(s.root, "Band", "Al", "01 - X [5].mp3")); got != "Band — Al" {
		t.Errorf("label of a song = %q", got)
	}
}
