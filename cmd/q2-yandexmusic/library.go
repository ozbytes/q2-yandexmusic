package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
)

// A playlist or Liked Songs saved to the card becomes a playlist on the Q2: once its last queued
// song is done, its saved songs are written, in Yandex's order, to a ".m3u" in the Q2's playlist
// folder (_explaylist_data beside the app's folder). Once the queue empties, the app asks Q2 Pod
// to update the Library and import those playlists, in one request (q2-pod's docs/internals.md,
// "Library update"), where the firmware can be asked. Q2 Pod runs it once nothing plays, so the
// answer may come much later, or after the app has started again: the request awaiting its answer
// is kept in .yandexmusic/library.json. The names the app has imported are kept in
// .yandexmusic/playlists.json: only those are sent as "import", which replaces a playlist of the
// name. A new name is sent as "add", which leaves a playlist the user already has alone; then the
// app's file is renamed "<name> (Yandex)" and added again.
//
// The queue's hooks only note the work and wake one goroutine (runLibrary), which writes the files,
// so a page request that finishes a list never waits for the card.

// libraryPoll is how often a request awaiting its answer looks for it; tests shorten it.
var libraryPoll = 2 * time.Second

// maxPlaylistName is q2-pod's LIB_NAME: the firmware keeps a playlist's name in 64 bytes, and a
// longer one would never be matched again, so each import would add another copy.
const maxPlaylistName = 63

// libState is library.json: the playlist files the app has written, the request awaiting its
// answer (its seq, the playlists in it by key, and which of them were sent as "add"), the
// playlists written and not sent yet, and the last answer's error, shown on the Downloads page
// until the next request.
type libState struct {
	Files map[string]string `json:"files,omitempty"` // the app's playlist files, by key: never the user's
	Seq   string            `json:"seq,omitempty"`
	Last  int64             `json:"last,omitempty"` // the last seq sent: a new one is always larger
	Sent  map[string]string `json:"sent,omitempty"`
	Adds  []string          `json:"adds,omitempty"`
	Names map[string]string `json:"names,omitempty"`
	Scan  bool              `json:"scan,omitempty"` // songs were saved or deleted since the last request
	// Del are saved songs being deleted, by id. It is written before the first file goes and
	// cleared after the playlists are tidied, so a delete the app is killed in is finished at the
	// next start.
	Del   []string `json:"del,omitempty"`
	Error string   `json:"error,omitempty"`
	// Unknown are keys whose add may have gone in: its answer was lost, or was an error. Manual are
	// keys whose name Q2 Pod then said exists, which may be the app's own import or the user's.
	Unknown map[string]bool `json:"unknown,omitempty"`
	Manual  map[string]bool `json:"manual,omitempty"`
}

type library struct {
	dir             string // the Q2's playlist folder
	ownedFile       string // .yandexmusic/playlists.json
	stateFile       string // .yandexmusic/library.json
	request, answer string // /tmp/q2-yandexmusic.library and its .done
	wake            chan struct{}
	ended           chan struct{} // closed once run has returned

	// work is held while the files are worked on, so one job runs at a time. st and owned change
	// only with both work and mu held: a holder of work reads them freely, others under mu.
	work sync.Mutex

	mu      sync.Mutex
	st      libState
	owned   map[string]string   // playlists.json: the names the app imported, by key
	todo    map[string]listInfo // lists done, waiting to be written
	del     []string            // saved songs to delete, by id
	drained bool                // the queue emptied after saving songs
	scanned int                 // how many songs were saved when the last request was sent
	byHand  bool                // the firmware can't be asked: the user runs Update Library
	wrote   bool                // a playlist file was written since the app started
}

func newLibrary(appDir, base string) *library {
	l := &library{dir: filepath.Join(filepath.Dir(appDir), "_explaylist_data"),
		ownedFile: filepath.Join(appDir, "playlists.json"), stateFile: filepath.Join(appDir, "library.json"),
		request: base + ".library", answer: base + ".library.done", wake: make(chan struct{}, 1),
		ended: make(chan struct{}), owned: map[string]string{}, todo: map[string]listInfo{}, scanned: -1}
	readJSON(l.ownedFile, &l.owned)
	readJSON(l.stateFile, &l.st)
	if l.owned == nil { // a file holding null
		l.owned = map[string]string{}
	}
	return l
}

func readJSON(path string, v any) {
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil && !os.IsNotExist(err) {
		log.Printf("library: %v", err)
	}
}

func (l *library) poke() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// playlistDone is the queue's onListDone: it copies the list, as the queue forgets it once this
// returns, and leaves the writing to runLibrary.
func (d *daemon) playlistDone(key string) {
	info, ok := d.dl.list(key)
	if !ok {
		return
	}
	d.lib.mu.Lock()
	d.lib.todo[key] = info
	d.lib.mu.Unlock()
	d.lib.poke()
}

// queueDrained is the queue's onDrained.
func (d *daemon) queueDrained() {
	d.lib.mu.Lock()
	d.lib.drained = true
	d.lib.mu.Unlock()
	d.lib.poke()
}

// runLibrary does the library's work until ctx ends, and then, once the queue has stopped, what was
// noted up to then.
func (d *daemon) runLibrary(ctx context.Context) {
	l := d.lib
	defer close(l.ended)
	d.readLibraryAnswer() // an answer that came while the app wasn't running
	t := time.NewTicker(libraryPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			// The queue's hooks can still be called as it stops (a song saved at that moment); its
			// goroutine has ended once they all have.
			<-d.dl.ended
			d.libraryJobs()
			return
		case <-l.wake:
		case <-t.C:
		}
		d.libraryJobs()
		d.readLibraryAnswer()
	}
}

// libraryJobs writes the playlists whose lists are done, and asks for the Library once the queue
// has emptied, or when a playlist was written while it is empty (its songs were all saved).
func (d *daemon) libraryJobs() {
	l := d.lib
	l.work.Lock()
	defer l.work.Unlock()
	l.mu.Lock()
	var keys []string
	for k := range l.todo {
		keys = append(keys, k)
	}
	drained := l.drained
	l.drained = false
	if drained && d.saved.songsSaved() != l.scanned { // not already asked for since the songs were saved
		l.st.Scan = true
	}
	del := l.del
	l.del = nil
	owed := len(del) > 0 || len(l.st.Del) > 0 // a delete just asked for, or one not finished yet
	l.mu.Unlock()
	deleted := owed && d.deleteSongs(del)
	sort.Strings(keys)
	for _, k := range keys {
		d.writePlaylist(k)
	}
	cur, _, _, waiting, _, _ := d.dl.snapshot()
	if drained || (len(keys) > 0 || deleted) && cur == nil && len(waiting) == 0 {
		d.askLibrary()
	}
}

// deleteLater hands saved songs to the library's goroutine to delete. Removing many files from the
// card takes longer than a page's reply may, so the press that asks for it is answered at once.
func (d *daemon) deleteLater(ids []string) {
	d.lib.mu.Lock()
	d.lib.del = append(d.lib.del, ids...)
	d.lib.mu.Unlock()
	d.lib.poke()
}

// deleteSongs removes saved songs and chapters from the card (these ids, and any a cut-off delete
// left owed), takes the songs out of the playlist files the app wrote, and notes that the Library
// has to be read again when a song goes: chapters are not the Library's business. What is owed is
// written down before the first file goes, so a delete the app is killed in is finished at the
// next start; with the card away it stays owed and is tried again. Each file needs only its own
// folder: a song the "Yandex Music" folder, a chapter the "Audiobooks" folder, so a user with books
// and no songs still has them deleted (saved.remove checks each file's folder). It reports whether
// the delete is finished and removed anything. Called with l.work held.
func (d *daemon) deleteSongs(ids []string) bool {
	l := d.lib
	l.mu.Lock()
	l.st.Del = append(l.st.Del, ids...)
	owed := append([]string(nil), l.st.Del...)
	l.mu.Unlock()
	// An id the index no longer has may have been a song, so it asks for the Library to be read.
	songs := false
	for _, id := range owed {
		if p, ok := d.saved.path(id); !ok || !d.saved.isChapter(p) {
			songs = true
			break
		}
	}
	l.mu.Lock()
	if songs {
		l.st.Scan = true
	}
	l.mu.Unlock()
	if len(ids) > 0 {
		l.save()
	}
	if !d.saved.here() && !d.saved.booksHere() {
		return false
	}
	paths, done := d.saved.remove(owed)
	if len(paths) == 0 && !done && !d.saved.here() {
		// Songs are owed but their folder isn't there, and no chapter went: nothing changed, so
		// the playlists and library.json are left alone until the next try.
		return false
	}
	gone := map[string]bool{}
	for _, p := range paths {
		gone[p] = true
	}
	// A line also goes when its song is no longer on the card at all: a delete that was cut off
	// removed files this run knows nothing of.
	missing := func(line string) bool {
		if gone[line] {
			return true
		}
		_, mine := songIDIn(d.saved.root, line)
		return mine && d.saved.here() && !exists(line)
	}
	// Only the files the app itself wrote (st.Files): a playlist of the user's in the same folder
	// is theirs to keep as it is.
	keys := make([]string, 0, len(l.st.Files))
	for k := range l.st.Files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	changed := map[string]string{}
	var emptied []string
	for _, key := range keys {
		name := l.st.Files[key]
		b, err := os.ReadFile(l.path(name))
		if err != nil {
			continue
		}
		var kept []string
		dropped := false
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimRight(line, "\r")
			if line != "" && missing(line) {
				dropped = true
			} else if line != "" {
				kept = append(kept, line)
			}
		}
		if !dropped {
			continue
		}
		if len(kept) == 0 {
			// A playlist with no song left: its file goes, and Q2 Pod is not asked to import it
			// again. ponytail: the playlist stays on the Q2 with its dead entries until the user
			// deletes it there; what Q2 Pod's import does with an empty file isn't known, and a
			// failed import would be asked again with every request.
			if err := os.Remove(l.path(name)); err != nil && !os.IsNotExist(err) {
				log.Printf("library: removing playlist %s: %v", name, err)
				continue
			}
			emptied = append(emptied, key)
			continue
		}
		if err := q2.WriteFile(l.path(name), []byte(strings.Join(kept, "\n")+"\n")); err != nil {
			log.Printf("library: rewriting playlist %s: %v", name, err)
			continue
		}
		changed[key] = name
	}
	l.mu.Lock()
	for key, name := range changed {
		if l.st.Manual[key] { // never asked for: the user imports it by hand
			l.byHand = true
		} else {
			l.st.Names = mergeNames(l.st.Names, map[string]string{key: name})
		}
		l.wrote = true
	}
	for _, key := range emptied {
		delete(l.st.Files, key)
		delete(l.st.Names, key)
		delete(l.st.Sent, key)
	}
	if done {
		l.st.Del = nil
	}
	l.mu.Unlock()
	l.save()
	log.Printf("library: deleted %d saved songs and chapters, rewrote %d playlists, removed %d", len(paths), len(changed), len(emptied))
	return done && len(owed) > 0
}

// writePlaylist writes the playlist file of a list that is done: the card path of each of its
// songs that is saved, in Yandex's order, a line each. A track saved as a book's chapter is left
// out, so a playlist never points into the Audiobooks folder. A list with none on the card writes
// nothing. Called with l.work held.
func (d *daemon) writePlaylist(key string) {
	l := d.lib
	l.mu.Lock()
	info, ok := l.todo[key]
	delete(l.todo, key)
	l.mu.Unlock()
	if !ok || key != "liked" && !strings.HasPrefix(key, "playlist:") {
		return
	}
	var b strings.Builder
	for _, id := range info.IDs {
		if p, on := d.saved.path(id); on && !d.saved.isChapter(p) && exists(p) {
			b.WriteString(p + "\n")
		}
	}
	if b.Len() == 0 {
		return
	}
	name := l.nameFor(key, info.Name)
	if name == "" {
		return
	}
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		log.Printf("library: %v", err)
		return
	}
	if err := q2.WriteFile(l.path(name), []byte(b.String())); err != nil {
		log.Printf("library: writing playlist %s: %v", name, err)
		return
	}
	l.mu.Lock()
	if l.st.Manual[key] { // never asked for: the user imports it by hand
		l.byHand = true
	} else {
		l.st.Names = mergeNames(l.st.Names, map[string]string{key: name})
	}
	l.st.Files = mergeNames(l.st.Files, map[string]string{key: name})
	l.wrote = true
	l.mu.Unlock()
	l.save()
}

func (l *library) path(name string) string { return filepath.Join(l.dir, name+".m3u") }

// nameFor is the playlist name of key: the one it was given before, else its title made into a
// file name. A title another list of the app's has gets the list's owner and number added; a name
// a file not the app's has (the user's) gets " (Yandex)". It is "" when no name is free. Called
// with work held.
// ponytail: a playlist renamed on Yandex keeps its first name on the Q2; following a rename would
// need the old playlist removed from the Q2, which the firmware's request can't do.
func (l *library) nameFor(key, title string) string {
	for _, m := range []map[string]string{l.st.Files, l.owned} {
		if n := m[key]; n != "" {
			return n
		}
	}
	name := playlistName(title)
	if l.taken(key, name) {
		name = suffixed(name, " ("+strings.ReplaceAll(strings.TrimPrefix(key, "playlist:"), ":", "-")+")")
	}
	if exists(l.path(name)) {
		name = suffixed(name, " (Yandex)")
	}
	if l.taken(key, name) || exists(l.path(name)) {
		log.Printf("library: no free name for %s", key)
		return ""
	}
	return name
}

// taken is whether another list of the app's has the name. Case is ignored, as on the card.
func (l *library) taken(key, name string) bool {
	for _, m := range []map[string]string{l.st.Files, l.owned} {
		for k, n := range m {
			if k != key && strings.EqualFold(n, name) {
				return true
			}
		}
	}
	return false
}

// playlistName is a title made into a playlist's name: what a file name can't hold is dropped,
// and it is cut to maxPlaylistName bytes at a character's start. Nothing left is "Playlist".
func playlistName(title string) string {
	s := strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return -1
		}
		return r
	}, title)
	s = strings.TrimRight(cut(strings.Trim(s, ". "), maxPlaylistName), ". ")
	if s == "" {
		return "Playlist"
	}
	return s
}

// suffixed is name with suffix added, the name cut so the whole still fits maxPlaylistName.
func suffixed(name, suffix string) string {
	return strings.TrimRight(cut(name, maxPlaylistName-len(suffix)), ". ") + suffix
}

// cut is s at most n bytes long, cut at a character's start.
func cut(s string, n int) string {
	for len(s) > n {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

// askLibrary writes the request for Update Library and the import of every playlist not yet
// imported, where the firmware has "library". A request awaiting its answer is replaced, carrying
// its playlists too, unless it has "add" lines: sent again, an add the first one imported would be
// answered "exists". Then the new work waits for that answer. Called with l.work held.
func (d *daemon) askLibrary() {
	l := d.lib
	if len(l.st.Names) == 0 && !l.st.Scan {
		return
	}
	if !hasCap("library") {
		l.mu.Lock()
		l.byHand, l.st.Names, l.st.Scan = true, nil, false
		l.mu.Unlock()
		l.save()
		return
	}
	if l.st.Seq != "" && len(l.st.Adds) > 0 {
		return
	}
	names := map[string]string{}
	var keys []string
	for _, m := range []map[string]string{l.st.Sent, l.st.Names} { // the newer name wins
		for k, n := range m {
			names[k] = n
		}
	}
	for k, n := range names {
		if exists(l.path(n)) { // a file the user deleted would make Q2 Pod refuse the whole request
			keys = append(keys, k)
		} else {
			delete(names, k)
		}
	}
	sort.Strings(keys)
	seq := max(time.Now().UnixMilli(), l.st.Last+1)
	lines := []string{strconv.FormatInt(seq, 10), "scan"}
	var adds []string
	for _, k := range keys {
		if l.owned[k] == names[k] {
			lines = append(lines, "import "+l.path(names[k]))
		} else {
			lines = append(lines, "add "+l.path(names[k]))
			adds = append(adds, k)
		}
	}
	if err := q2.WriteFile(l.request, []byte(strings.Join(lines, "\n")+"\n")); err != nil {
		log.Printf("library: %v", err)
		return
	}
	l.mu.Lock()
	// A delete still owed (the card away) carries over: it is cleared only once its files are gone.
	l.st = libState{Files: l.st.Files, Seq: lines[0], Last: seq, Sent: names, Adds: adds,
		Del: l.st.Del, Unknown: l.st.Unknown, Manual: l.st.Manual}
	l.scanned = d.saved.songsSaved()
	l.mu.Unlock()
	l.save()
}

// readLibraryAnswer looks for Q2 Pod's answer to the request awaiting one. "ok" makes the names
// sent the app's; a name "exists" left alone is renamed and added again; an error is kept for the
// Downloads page, and its playlists wait for the next request, so a failing request isn't asked
// again in a loop. A request that is gone with no answer (the Q2 restarted, emptying /tmp) is
// written again: Q2 Pod may have run it before, so its adds become unknown, as do an error's.
// An unknown add answered "exists" may be the app's own import, so it is neither renamed nor
// imported: its file is kept current and the Downloads page says to import it by hand.
// ponytail: an answer lost to a power-off, or an error after some imports, leaves those playlists
// to the user's Import Playlists; Q2 Pod keeping its answer where a power-off doesn't wipe it, or
// telling an app which playlists exist, would let the app carry on by itself.
// While other work runs it does nothing: runLibrary looks again soon.
func (d *daemon) readLibraryAnswer() {
	l := d.lib
	if !l.work.TryLock() {
		return
	}
	defer l.work.Unlock()
	if l.st.Seq == "" {
		return
	}
	b, err := os.ReadFile(l.answer)
	text := strings.ReplaceAll(string(b), "\r", "")
	first, rest, _ := strings.Cut(text, "\n")
	seq, result, _ := strings.Cut(first, " ")
	if err != nil || seq != l.st.Seq {
		if _, err := os.Stat(l.request); os.IsNotExist(err) {
			l.mu.Lock()
			l.st.Unknown = addKeys(l.st.Unknown, l.st.Adds)
			l.st.Names, l.st.Scan = mergeNames(l.st.Sent, l.st.Names), true
			l.st.Seq, l.st.Sent, l.st.Adds = "", nil, nil
			l.mu.Unlock()
			d.askLibrary()
		}
		return
	}
	left := map[string]bool{}
	for _, line := range strings.Split(rest, "\n") {
		if p, ok := strings.CutPrefix(line, "exists "); ok {
			left[strings.TrimSuffix(filepath.Base(p), ".m3u")] = true
		}
	}
	ok := result == "ok"
	l.mu.Lock()
	sent, adds := l.st.Sent, l.st.Adds
	l.st.Seq, l.st.Sent, l.st.Adds = "", nil, nil
	if !ok {
		l.st.Error = strings.TrimPrefix(result, "error ")
		log.Printf("library: Q2 Pod answered: %s", l.st.Error)
	}
	l.mu.Unlock()
	added := map[string]bool{}
	for _, k := range adds {
		added[k] = true
	}
	for k, n := range sent {
		l.mu.Lock()
		unknown := l.st.Unknown[k]
		l.mu.Unlock()
		switch {
		case added[k] && left[n] && unknown:
			l.mu.Lock()
			delete(l.st.Unknown, k)
			delete(l.st.Names, k)
			l.st.Manual = addKeys(l.st.Manual, []string{k})
			l.byHand, l.wrote = true, true
			l.mu.Unlock()
		case added[k] && left[n]:
			l.rename(k, n)
		case ok:
			l.mu.Lock()
			l.owned[k] = n
			delete(l.st.Unknown, k)
			l.mu.Unlock()
		default:
			l.mu.Lock()
			if added[k] {
				l.st.Unknown = addKeys(l.st.Unknown, []string{k})
			}
			l.st.Names = mergeNames(map[string]string{k: n}, l.st.Names)
			l.mu.Unlock()
		}
	}
	l.save()
	if ok {
		d.askLibrary() // what waited for this answer, and names renamed above
	}
}

// rename moves the app's playlist file whose name the user's playlist has to "<name> (Yandex)",
// to be added again. One that already has that suffix, or whose new name is in use, is given up
// and its file removed. Called with work held.
func (l *library) rename(key, name string) {
	next := suffixed(name, " (Yandex)")
	if strings.HasSuffix(name, " (Yandex)") || l.taken(key, next) || exists(l.path(next)) {
		log.Printf("library: playlist %s: the user has one by that name, and %q is taken", key, next)
		os.Remove(l.path(name))
		l.mu.Lock()
		delete(l.st.Files, key)
		l.mu.Unlock()
		return
	}
	if err := os.Rename(l.path(name), l.path(next)); err != nil {
		log.Printf("library: %v", err)
		return
	}
	l.mu.Lock()
	l.st.Names = mergeNames(l.st.Names, map[string]string{key: next})
	l.st.Files = mergeNames(l.st.Files, map[string]string{key: next})
	l.mu.Unlock()
}

// addKeys is set with keys added, made when nil.
func addKeys(set map[string]bool, keys []string) map[string]bool {
	if set == nil {
		set = map[string]bool{}
	}
	for _, k := range keys {
		set[k] = true
	}
	return set
}

// mergeNames is a and b together, b's name winning for a key in both.
func mergeNames(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range []map[string]string{a, b} {
		for k, n := range m {
			out[k] = n
		}
	}
	return out
}

// save writes library.json and playlists.json. Called with work held.
func (l *library) save() {
	l.mu.Lock()
	st, err1 := json.Marshal(l.st)
	owned, err2 := json.Marshal(l.owned)
	l.mu.Unlock()
	if err1 != nil || err2 != nil {
		return
	}
	for path, b := range map[string][]byte{l.stateFile: st, l.ownedFile: owned} {
		if err := q2.WriteFile(path, b); err != nil {
			log.Printf("library: %v", err)
		}
	}
}
