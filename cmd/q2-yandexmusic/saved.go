package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// saved is the folder of songs saved to the card ("Yandex Music/" beside the app's own folder),
// and the audiobook chapters the app saved in "Audiobooks/" beside it. The files are ordinary
// music files, so Q2 Pod's own library finds them. saved keeps an index of which Yandex ids are
// there, for the pages to show and for the download queue to skip.
type saved struct {
	root      string // the "Yandex Music" folder
	books     string // the "Audiobooks" folder, shared with the user's own books
	shelfFile string // books.json, where the shelf is kept

	mu    sync.Mutex
	paths map[string]string // song or chapter id to its file
	shelf map[string]string // book id to its folder's name under books
}

func newSaved(root, books, shelfFile string) *saved {
	s := &saved{root: root, books: books, shelfFile: shelfFile, paths: map[string]string{}}
	s.shelf = loadShelf(shelfFile)
	return s
}

// savedExt reports whether name is a saved song's file: it ends in "[id].mp3" or "[id].flac".
func savedExt(name string) bool {
	if !idInName.MatchString(name) {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".mp3" || ext == ".flac"
}

// scan reads both folders again: it indexes every saved song and chapter and removes the ".part"
// files a download left behind when it was cut off. A missing folder is an empty one.
func (s *saved) scan() {
	found := map[string]string{}
	filepath.WalkDir(s.root, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		name := e.Name()
		if strings.HasSuffix(name, ".part") {
			if err := os.Remove(p); err != nil {
				log.Printf("saved: removing %s: %v", p, err)
			}
			return nil
		}
		if savedExt(name) {
			if id, ok := songIDIn(s.root, p); ok {
				found[id] = p
			}
		}
		return nil
	})
	s.scanBooks(found)
	s.mu.Lock()
	s.paths = found
	s.mu.Unlock()
}

// path is the file of the saved song with this id.
func (s *saved) path(id string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.paths[id]
	return p, ok
}

// songsSaved is how many songs are saved, leaving out the chapters: the Library is asked to update
// when this changes, and chapters never ask it.
func (s *saved) songsSaved() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, p := range s.paths {
		if !s.isChapter(p) {
			n++
		}
	}
	return n
}

// add notes that the song with this id is now saved at path.
func (s *saved) add(id, path string) {
	s.mu.Lock()
	s.paths[id] = path
	s.mu.Unlock()
}

// forget drops a song whose file was found missing.
func (s *saved) forget(id string) {
	s.mu.Lock()
	delete(s.paths, id)
	s.mu.Unlock()
}

// place is where the song's file goes, less its extension, with its folders made:
// <album artist>/<year> - <album>/NN - Title [id]. The id in the name keeps two songs from ever
// sharing a path. Every part is cleaned so the path stays inside the root and is fit for FAT.
// The id is kept exactly as Yandex gave it, since the app finds a saved song again by reading it
// from the file name. An id that is empty or has anything but ASCII letters, digits, "-" and "_"
// can't be put in a name safely, so place returns "" and makes no folders: that song can't be saved.
func (s *saved) place(t yandex.Track) string {
	if !idInName.MatchString("[" + t.ID + "].x") {
		log.Printf("saved: song id %q can't be saved to the card", t.ID)
		return ""
	}
	artist := t.AlbumArtist
	if artist == "" && len(t.Artists) > 0 {
		artist = t.Artists[0]
	}
	dir := filepath.Join(s.root, namePart(artist, "Unknown Artist"))
	if t.Album != "" {
		album := namePart(t.Album, "Unknown Album")
		if t.Year > 0 {
			album = namePart(fmt.Sprintf("%d - %s", t.Year, t.Album), "Unknown Album")
		}
		dir = filepath.Join(dir, album)
	}
	prefix := ""
	switch {
	case t.Number > 0 && t.Disc > 1:
		prefix = fmt.Sprintf("%d-%02d - ", t.Disc, t.Number)
	case t.Number > 0:
		prefix = fmt.Sprintf("%02d - ", t.Number)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("saved: %v", err)
	}
	return filepath.Join(dir, fmt.Sprintf("%s%s [%s]", prefix, namePart(t.Title, "Song"), t.ID))
}

// namePart is s made into one file or folder name, or fallback when nothing is left of it.
// safeName replaces what FAT refuses and bounds the length; a name that is only dots or spaces
// would come out empty, and one cut at the length bound could end in a dot or space again.
func namePart(s, fallback string) string {
	if strings.Trim(s, ". ") == "" {
		return fallback
	}
	s = strings.TrimRight(safeName(s), ". ")
	if s == "" {
		return fallback
	}
	return s
}

// artists are the artist folders, sorted without regard to case. Hidden folders are left out.
func (s *saved) artists() []string {
	return sortedFold(s.subdirs(s.root))
}

// albums are the album folders under an artist, and how many songs sit in the artist's folder
// itself (songs saved with no album).
func (s *saved) albums(artist string) (albums []string, loose int) {
	dir := filepath.Join(s.root, artist)
	if artist == "" || artist == "." || artist == ".." || artist != filepath.Base(artist) {
		return nil, 0
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() && savedExt(e.Name()) {
			loose++
		}
	}
	return sortedFold(s.subdirs(dir)), loose
}

func (s *saved) subdirs(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out
}

func sortedFold(names []string) []string {
	sort.Slice(names, func(i, j int) bool {
		a, b := strings.ToLower(names[i]), strings.ToLower(names[j])
		if a != b {
			return a < b
		}
		return names[i] < names[j]
	})
	return names
}

// hasArtist is whether an artist folder with this name is saved.
func (s *saved) hasArtist(name string) bool {
	for _, a := range s.artists() {
		if a == name {
			return true
		}
	}
	return false
}

// savedSong is one saved song, as the pages that pick songs to delete show it.
type savedSong struct {
	ID    string
	Title string // the file's name less its [id] and extension: "07 - Song"
	Path  string
}

// plainName is whether name is one folder's own name: not empty, not "." or "..", and with no
// separator in it. A request can't name anything outside the saved folder through such a name.
func plainName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`) && name == filepath.Base(name)
}

// songsIn are the saved songs directly in dir, in order of name. A song is listed only where the
// index has it: a copy of a saved song that the user put elsewhere in the folder has the same id
// in its name, and deleting goes by id, so a row must always be the file that would be removed.
func (s *saved) songsIn(dir string) []savedSong {
	entries, _ := os.ReadDir(dir)
	var out []savedSong
	for _, e := range entries {
		if e.IsDir() || !savedExt(e.Name()) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if id, ok := songIDIn(s.root, p); ok && s.holds(id, p) {
			out = append(out, savedSong{ID: id, Path: p,
				Title: strings.TrimRight(idInName.ReplaceAllString(e.Name(), ""), " ")})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out
}

// albumSongs are an album's songs, in order of name. Like albums, it shows nothing for names that
// aren't plain folder names.
func (s *saved) albumSongs(artist, album string) []savedSong {
	if !plainName(artist) || !plainName(album) {
		return nil
	}
	return s.songsIn(filepath.Join(s.root, artist, album))
}

// artistLoose are the songs saved straight into an artist's folder (songs with no album).
func (s *saved) artistLoose(artist string) []savedSong {
	if !plainName(artist) {
		return nil
	}
	return s.songsIn(filepath.Join(s.root, artist))
}

// albumIDs are the ids of an album's songs; artistIDs of every song under an artist.
func (s *saved) albumIDs(artist, album string) []string {
	var ids []string
	for _, song := range s.albumSongs(artist, album) {
		ids = append(ids, song.ID)
	}
	return ids
}

func (s *saved) artistIDs(artist string) []string {
	var ids []string
	for _, song := range s.artistLoose(artist) {
		ids = append(ids, song.ID)
	}
	albums, _ := s.albums(artist)
	for _, a := range albums {
		ids = append(ids, s.albumIDs(artist, a)...)
	}
	return ids
}

// holds is whether the index has the song with this id at exactly this path.
func (s *saved) holds(id, path string) bool {
	p, ok := s.path(id)
	return ok && p == path
}

// here is whether the songs' saved folder can be worked on: the card is in and the folder is there. With
// the card lent to USB storage every file looks missing, which must not be taken for deleted.
func (s *saved) here() bool {
	info, err := os.Stat(s.root)
	return cardReady() && err == nil && info.IsDir()
}

// remove deletes the saved songs and chapters with these ids from the card and returns the files
// removed. A file is found through the index alone, never by a path given from outside, and its
// path is checked again before it goes: it must be a file of that song's own inside the saved
// folder, or that chapter's own file in a book's folder. So nothing but the app's own files can
// go; an id the index doesn't hold is passed over. A file that is already gone counts as removed.
// Each folder left empty is then removed, up to but never including either root; a folder that
// still holds anything (another song, a picture the user put there) stays. done is false when the
// card or a folder went away, or a file couldn't be removed: the files not removed are still
// saved, and the caller tries again later.
func (s *saved) remove(ids []string) (paths []string, done bool) {
	done = true
	dirs := map[string]bool{}
	for _, id := range ids {
		p, ok := s.path(id)
		if !ok {
			continue
		}
		// A chapter's path is under the books folder; anything else is checked as a song.
		chapter := under(s.books, filepath.Dir(p))
		here := s.here
		if chapter {
			here = s.booksHere
		}
		if !here() {
			done = false
			continue
		}
		if chapter {
			if got, mine := chapterID(filepath.Base(p)); !mine || got != id || !s.isChapter(p) {
				log.Printf("saved: %s is not chapter %s's file; left alone", p, id)
				s.forget(id)
				continue
			}
		} else if got, mine := songIDIn(s.root, p); !mine || got != id || !savedExt(filepath.Base(p)) {
			log.Printf("saved: %s is not song %s's file; left alone", p, id)
			s.forget(id)
			continue
		}
		info, err := os.Lstat(p)
		switch {
		case err == nil && !info.Mode().IsRegular():
			log.Printf("saved: %s is not a file; left alone", p)
			s.forget(id)
			continue
		case err == nil:
			err = os.Remove(p)
		}
		if err != nil && !os.IsNotExist(err) {
			log.Printf("saved: removing %s: %v", p, err) // it stays saved, and is tried again
			done = false
			continue
		}
		if err != nil && !here() { // it only looks gone: the card went away under the app
			done = false
			continue
		}
		s.forget(id)
		paths = append(paths, p)
		dirs[filepath.Dir(p)] = true
	}
	for dir := range dirs {
		// os.Remove takes only an empty folder. Walk up from the file's folder, stopping at the
		// first folder still in use and never reaching either root.
		for ; s.inside(dir); dir = filepath.Dir(dir) {
			if os.Remove(dir) != nil {
				break
			}
		}
	}
	return paths, done
}

// inside is whether dir is a folder strictly under the saved folder or the books folder.
func (s *saved) inside(dir string) bool {
	return under(s.root, dir) || under(s.books, dir)
}

// under is whether dir is strictly under root.
func under(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
