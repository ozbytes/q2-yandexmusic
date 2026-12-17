package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// Audiobooks are saved in "Audiobooks/" beside "Yandex Music/", one folder per book, so Q2 Pod's
// Library lists them under its Audiobooks row and keeps their place and speed. The user's own
// books live in the same folder, so the app counts as its own only the files named exactly as it
// names chapters, directly inside a book's folder; everything else there is never listed, counted,
// written into or deleted.

// chapterName is the name of a chapter the app saved: "007 - Title [109114177].mp3". It is
// stricter than a song's name on purpose: other tools name files "Title [abc123].mp3" too.
var chapterName = regexp.MustCompile(`^\d{3,} - .* \[(\d+)\]\.mp3$`)

// allDigits is a chapter id that can go in a chapter's file name.
var allDigits = regexp.MustCompile(`^\d+$`)

const (
	// A chapter's full path must stay under 256 bytes, or Q2 Pod ignores a press on it. With
	// "/mnt/mmc/Audiobooks/" (20 bytes), a folder of 100 bytes and a " [book id]" suffix, a slash,
	// a three-digit number, a title of 80 bytes, the chapter's id and ".mp3", the path stays near 240.
	bookDirMax     = 100 // bytes of a book's folder name, before any " [<book id>]"
	chapterNameMax = 80  // bytes of the chapter's title in its file name
)

// chapterID is the chapter's id when name is the name of a chapter the app saved.
func chapterID(name string) (id string, ok bool) {
	m := chapterName.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// chapterTitle is the chapter's title without the book's title in front: Yandex often names a
// chapter "Author. «Book». Part 1", and "Part 1" is what a chapter list needs. The separators
// after the book's title (". ", " - ", ": ", " — " and spaces) go with it. The whole title is kept
// when it doesn't start with the book's, the book's title runs on into a word ("Bookends"), or
// nothing would be left.
func chapterTitle(book, chapter string) string {
	if book == "" || !strings.HasPrefix(chapter, book) {
		return chapter
	}
	after := chapter[len(book):]
	rest := strings.TrimLeft(after, " ")
	for _, sep := range []string{".", ":", "-", "—"} {
		if strings.HasPrefix(rest, sep) {
			rest = strings.TrimLeft(rest[len(sep):], " ")
			break
		}
	}
	if rest == "" || rest == after { // nothing left, or the book's title runs on into a word
		return chapter
	}
	return rest
}

// shortName is s cleaned into a file or folder name and cut to n bytes at a character's start,
// with no dot or space left at its end; fallback when nothing is left.
func shortName(s, fallback string, n int) string {
	s = strings.TrimRight(cut(namePart(s, fallback), n), ". ")
	if s == "" {
		return fallback
	}
	return s
}

// loadShelf reads books.json: which folder each book the app saved is in. A missing file is an
// empty shelf.
func loadShelf(path string) map[string]string {
	shelf := map[string]string{}
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &shelf)
	}
	if err != nil && !os.IsNotExist(err) {
		log.Printf("saved: %v", err)
	}
	if shelf == nil { // a file holding null
		shelf = map[string]string{}
	}
	return shelf
}

// scanBooks indexes into found every chapter in a folder directly under the books folder, and
// removes a cut-off download's ".part" there only when its name, less ".part", is a chapter's.
// Files anywhere else under the books folder are the user's own and are left alone.
func (s *saved) scanBooks(found map[string]string) {
	dirs, _ := os.ReadDir(s.books)
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := filepath.Join(s.books, d.Name())
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			if !f.Type().IsRegular() {
				continue
			}
			p := filepath.Join(dir, f.Name())
			if name, part := strings.CutSuffix(f.Name(), ".part"); part {
				if _, ok := chapterID(name); ok {
					if err := os.Remove(p); err != nil {
						log.Printf("saved: removing %s: %v", p, err)
					}
				}
				continue
			}
			if id, ok := chapterID(f.Name()); ok {
				found[id] = p
			}
		}
	}
}

// isChapter is whether path is one of the app's chapter files: named as a chapter, directly
// inside a folder that is directly under the books folder. The folder is compared first, as that
// is cheaper than matching the name and rules out every song.
func (s *saved) isChapter(path string) bool {
	clean := filepath.Clean(path)
	dir := filepath.Dir(clean)
	if filepath.Dir(dir) != filepath.Clean(s.books) || !plainName(filepath.Base(dir)) {
		return false
	}
	_, ok := chapterID(filepath.Base(clean))
	return ok
}

// booksHere is whether the books folder can be worked on: the card is in and the folder is there.
func (s *saved) booksHere() bool {
	info, err := os.Stat(s.books)
	return cardReady() && err == nil && info.IsDir()
}

// bookDir is the name of the folder book b's chapters go in, remembered in the shelf. A book keeps
// the folder it was given; without a shelf entry, the folder already holding one of its chapters
// is its own. A new book's folder is "<Title> (<first narrator>)", or just the title with no
// narrator. When that name is another book's, or a folder of that name already holds anything
// (the user's own copy, say), the book's id is added: two books never share a folder. bookDir
// makes no folder. A book whose id isn't all digits gets "": its id couldn't keep its folder
// apart from another book's, so it can't be saved.
func (s *saved) bookDir(b yandex.Book) string {
	if !allDigits.MatchString(b.ID) {
		log.Printf("saved: book id %q can't be saved to the card", b.ID)
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if dir, ok := s.shelf[b.ID]; ok {
		return dir
	}
	dir := ""
	for _, ch := range b.Chapters {
		if p, ok := s.paths[ch.ID]; ok && s.isChapter(p) {
			dir = filepath.Base(filepath.Dir(p))
			break
		}
	}
	if dir == "" {
		name := b.Title
		if len(b.Narrators) > 0 && b.Narrators[0] != "" {
			name += " (" + b.Narrators[0] + ")"
		}
		dir = shortName(name, "Book", bookDirMax)
		if s.shelved(dir) || !emptyDir(filepath.Join(s.books, dir)) {
			dir += " [" + b.ID + "]"
		}
	}
	// ponytail: the shelf never forgets a book, also once its folder is deleted, so a later book with
	// the same title and narrator still gets " [<id>]" added though the plain name is free again.
	// Dropping the book's entry when its folder is removed would remove this.
	s.shelf[b.ID] = dir
	s.writeShelf()
	return dir
}

// shelved is whether a book on the shelf has the folder dir. Case is ignored, as the card's file
// system ignores it: "T (N)" and "t (n)" are one folder there. Called with s.mu held.
func (s *saved) shelved(dir string) bool {
	for _, d := range s.shelf {
		if strings.EqualFold(d, dir) {
			return true
		}
	}
	return false
}

// emptyDir is whether dir is missing or holds nothing.
func emptyDir(dir string) bool {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return true
	}
	return err == nil && len(entries) == 0
}

// writeShelf saves the shelf to books.json. A failed write is logged; the shelf is still kept for
// this run. Called with s.mu held.
func (s *saved) writeShelf() {
	b, err := json.Marshal(s.shelf)
	if err == nil {
		err = q2.WriteFile(s.shelfFile, b)
	}
	if err != nil {
		log.Printf("saved: writing the shelf: %v", err)
	}
}

// chapterPlace is where a chapter's file goes in the book's folder dir, less its extension, with
// the folder made: "<books>/<dir>/007 - Part 7 [id]". The number is the chapter's place in the
// book, so name order is listening order; the title drops the book's title in front. A chapter
// whose id isn't all digits or that has no place, or a dir that isn't one plain folder name, can't
// be saved: chapterPlace returns "" and makes nothing.
func (s *saved) chapterPlace(dir string, t yandex.Track, bookTitle string) string {
	if !allDigits.MatchString(t.ID) || t.Number < 1 || !plainName(dir) {
		log.Printf("saved: chapter %q (number %d) in %q can't be saved to the card", t.ID, t.Number, dir)
		return ""
	}
	folder := filepath.Join(s.books, dir)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		log.Printf("saved: %v", err)
	}
	title := shortName(chapterTitle(bookTitle, t.Title), "Chapter", chapterNameMax)
	return filepath.Join(folder, fmt.Sprintf("%03d - %s [%s]", t.Number, title, t.ID))
}

// savedBook is one book folder on the card holding chapters the app saved.
type savedBook struct {
	Dir string
	IDs []string // its chapters' ids, in name order
}

// chapterFolders groups the index's chapters by the name of their book's folder. An entry counts
// only when its path is the app's chapter file for that very id, the rule scan indexes by, so an
// entry that names another file counts nowhere. savedBooks, hasBooks and chapterCounts all answer
// from it, from memory and without reading the card, so the pages can ask at each request and the
// three always agree. A chapter deleted behind the app's back counts until the folder is read
// again. Called with s.mu held.
func (s *saved) chapterFolders() map[string][]savedSong {
	folders := map[string][]savedSong{}
	for id, p := range s.paths {
		if !s.isChapter(p) {
			continue
		}
		if got, _ := chapterID(filepath.Base(p)); got != id {
			continue
		}
		dir := filepath.Base(filepath.Dir(p))
		folders[dir] = append(folders[dir], savedSong{ID: id, Path: p})
	}
	return folders
}

// savedBooks are the folders directly under the books folder that hold at least one of the app's
// chapters, sorted without regard to case, each with its chapters in name order.
func (s *saved) savedBooks() []savedBook {
	s.mu.Lock()
	folders := s.chapterFolders()
	s.mu.Unlock()
	dirs := make([]string, 0, len(folders))
	for dir := range folders {
		dirs = append(dirs, dir)
	}
	var out []savedBook
	for _, dir := range sortedFold(dirs) {
		chs := folders[dir]
		sort.Slice(chs, func(i, j int) bool { return filepath.Base(chs[i].Path) < filepath.Base(chs[j].Path) })
		ids := make([]string, len(chs))
		for i, ch := range chs {
			ids[i] = ch.ID
		}
		out = append(out, savedBook{Dir: dir, IDs: ids})
	}
	return out
}

// hasBooks is whether the index holds any of the app's chapters, so the menu and the Books page
// know whether to offer Saved Books.
func (s *saved) hasBooks() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.chapterFolders()) > 0
}

// bookChapters are the app's chapters in the book folder dir, in name order. A chapter is listed
// only where the index has it, as songs are, so a row is always the file that would be removed.
func (s *saved) bookChapters(dir string) []savedSong {
	if !plainName(dir) {
		return nil
	}
	folder := filepath.Join(s.books, dir)
	entries, _ := os.ReadDir(folder)
	var out []savedSong
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		id, ok := chapterID(e.Name())
		p := filepath.Join(folder, e.Name())
		if ok && s.holds(id, p) {
			out = append(out, savedSong{ID: id, Path: p,
				Title: strings.TrimRight(idInName.ReplaceAllString(e.Name(), ""), " ")})
		}
	}
	sort.Slice(out, func(i, j int) bool { return filepath.Base(out[i].Path) < filepath.Base(out[j].Path) })
	return out
}

// chapterCounts is how many of each book's chapters are on the card, by book id, counted in the
// index under the book's folder on the shelf. A book not on the shelf, or with none of its chapters
// on the card, is left out. One call serves a whole page of books, with one pass over the index.
func (s *saved) chapterCounts() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	folders := s.chapterFolders()
	counts := map[string]int{}
	for id, dir := range s.shelf {
		if n := len(folders[dir]); n > 0 {
			counts[id] = n
		}
	}
	return counts
}

// label names where a saved file is, for messages: "Artist — Album" for a song, the book's folder
// name for a chapter; "" when the song's folder can't be named.
func (s *saved) label(path string) string {
	if s.isChapter(path) {
		return filepath.Base(filepath.Dir(path))
	}
	rel, err := filepath.Rel(s.root, filepath.Dir(path))
	if err != nil {
		return ""
	}
	return strings.ReplaceAll(filepath.ToSlash(rel), "/", " — ")
}
