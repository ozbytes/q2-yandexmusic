package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// Covers beside the rows of the app's lists (q2-pod's docs/librespot.md, Covers; Q2 Pod lists the
// word "art" in its capability file when it can show them). Q2 Pod draws a row's cover from
// /tmp/q2-yandexmusic.art/<key>.jpg, the key a hash of the row's uri and context, and looks for
// them only as it draws a list, so a reply's covers are put in place before the reply goes. Each
// cover is fetched once per Yandex address into a store beside it and linked to each row that
// shows it, so an album's songs share one download.

// Timings and limits, which tests change.
var (
	artWait    = 4 * time.Second // the longest a reply waits for its covers
	artTimeout = 8 * time.Second // one cover's fetch, which goes on after the reply stops waiting
	artSlots   = 4               // covers fetched at once
	keepCovers = 400             // covers kept in the store, by address (100 px JPEGs: 3 to 6 KB)
	keepArt    = 500             // row files kept for Q2 Pod (Q2 Pod pages a list up to 500 rows); /tmp is the Q2's memory
	artRetry   = 5 * time.Minute // a cover that failed isn't asked for again before this
)

const (
	artSize     = "100x100" // the size asked of Yandex; Q2 Pod shows covers 64 px square
	artMaxPx    = 128       // Q2 Pod's limit either way
	artMaxBytes = 64 << 10  // a bigger reply is not a 100 px cover
)

type covers struct {
	art, store string // the row files Q2 Pod reads, and the covers by address

	mu       sync.Mutex               // also held while files are placed, stored or cleared
	gen      int                      // raised by reset: a fetch or reply begun before it writes nothing
	inflight map[string]chan struct{} // an address being fetched, closed when its fetch ends
	failed   map[string]time.Time     // an address whose fetch was refused, and when
	slots    chan struct{}
}

func newCovers(art, store string) *covers {
	return &covers{art: art, store: store, inflight: map[string]chan struct{}{}, failed: map[string]time.Time{},
		slots: make(chan struct{}, artSlots)}
}

// reset empties both folders (left from the app's last run, or the account signing out) and makes
// them. A cover still being fetched, and a reply still placing its rows' covers, write nothing
// after it.
func (cv *covers) reset() {
	cv.mu.Lock()
	defer cv.mu.Unlock()
	cv.gen++
	cv.inflight, cv.failed = map[string]chan struct{}{}, map[string]time.Time{}
	for _, d := range []string{cv.art, cv.store} {
		os.RemoveAll(d)
		if err := os.MkdirAll(d, 0o755); err != nil {
			log.Printf("covers: %v", err)
		}
	}
}

// artKey is a row's cover's name as Q2 Pod looks for it: FNV-1a 32 over the row's uri, a tab and
// its context, as 8 lowercase hex digits.
func artKey(uri, context string) string { return hash32(uri + "\t" + context) }

func hash32(s string) string {
	h := fnv.New32a()
	io.WriteString(h, s)
	return fmt.Sprintf("%08x", h.Sum32())
}

// stored is the store's file for a cover address.
func (cv *covers) stored(uri string) string { return filepath.Join(cv.store, hash32(uri)+".jpg") }

// ensure gives each of rows the cover at the address beside it in uris (in step with rows; "" for
// none), waiting at most wait for covers not yet fetched. A row with no cover has its file
// removed. A row whose cover isn't stored (still on its way, failed, or trimmed from the store)
// keeps the file it has: a row's key holds its list and its song or album, so that file is its
// own cover from before. Such a row's cover isn't fetched again either: a list with more covers
// than the store keeps would otherwise fetch them all again each time it is opened.
func (cv *covers) ensure(ctx context.Context, c *yandex.Client, rows []q2spot.Row, uris []string, wait time.Duration) {
	cv.mu.Lock()
	gen := cv.gen
	cv.mu.Unlock()
	var waits []chan struct{}
	for i, u := range uris {
		if i < len(rows) && u != "" && exists(cv.rowFile(rows[i])) && !exists(cv.stored(u)) {
			continue
		}
		if w := cv.fetch(ctx, c, u); w != nil {
			waits = append(waits, w)
		}
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
wait:
	for _, w := range waits {
		select {
		case <-w:
		case <-deadline.C:
			break wait
		case <-ctx.Done():
			return
		}
	}
	cv.mu.Lock()
	defer cv.mu.Unlock()
	if cv.gen != gen {
		return // signed out meanwhile: these covers are the last account's
	}
	keepArtFiles, keepStored := map[string]bool{}, map[string]bool{}
	now := time.Now()
	for i, row := range rows {
		dst := cv.rowFile(row)
		key := filepath.Base(dst)
		if i >= len(uris) || uris[i] == "" {
			os.Remove(dst)
			continue
		}
		src := cv.stored(uris[i])
		if !exists(src) {
			if exists(dst) {
				os.Chtimes(dst, now, now)
				keepArtFiles[key] = true
			}
			continue
		}
		if err := place(src, dst); err != nil {
			log.Printf("covers: %v", err)
			continue
		}
		os.Chtimes(dst, now, now) // in use: the last to go when the folders are trimmed
		os.Chtimes(src, now, now)
		keepArtFiles[key], keepStored[filepath.Base(src)] = true, true
	}
	trimDir(cv.store, keepCovers, keepStored)
	trimDir(cv.art, keepArt, keepArtFiles)
}

// fetch starts fetching the cover at uri into the store unless it is there or on its way, and
// returns what to wait on for it (nil when there is nothing to wait for).
func (cv *covers) fetch(ctx context.Context, c *yandex.Client, uri string) chan struct{} {
	if uri == "" {
		return nil
	}
	cv.mu.Lock()
	defer cv.mu.Unlock()
	if w := cv.inflight[uri]; w != nil {
		return w
	}
	if exists(cv.stored(uri)) {
		return nil
	}
	if at, ok := cv.failed[uri]; ok {
		if time.Since(at) < artRetry {
			return nil // failed a moment ago: shown without it, not waited for again
		}
		delete(cv.failed, uri)
	}
	w := make(chan struct{})
	cv.inflight[uri] = w
	gen := cv.gen
	go func() {
		defer func() {
			cv.mu.Lock()
			if cv.inflight[uri] == w {
				delete(cv.inflight, uri)
			}
			cv.mu.Unlock()
			close(w)
		}()
		// A cover still waiting for a slot once its reply has stopped waiting is dropped, so a slow
		// cover server can't build a queue that holds up the lists opened after; the next opening
		// asks for it again.
		select {
		case cv.slots <- struct{}{}:
		case <-time.After(artWait):
			return
		case <-ctx.Done():
			return
		}
		defer func() { <-cv.slots }()
		// Only a refusal that would repeat is remembered. A dropped connection or a timeout is
		// tried again at the next opening: Wi-Fi is often back by then.
		fail := func(err error, repeats bool) {
			log.Printf("cover %s: %v", hash32(uri), err)
			cv.mu.Lock()
			if repeats && cv.gen == gen {
				cv.failed[uri] = time.Now()
			}
			cv.mu.Unlock()
		}
		fctx, cancel := context.WithTimeout(ctx, artTimeout)
		defer cancel()
		var buf bytes.Buffer
		if _, err := c.Download(fctx, yandex.CoverURL(uri, artSize), &limitWriter{&buf, artMaxBytes}); err != nil {
			fail(err, refused(err))
			return
		}
		pic, err := asJPEG(buf.Bytes())
		if err != nil {
			fail(err, true)
			return
		}
		cv.mu.Lock()
		defer cv.mu.Unlock()
		if cv.gen != gen {
			return // signed out meanwhile
		}
		if err := writeWhole(cv.stored(uri), pic); err != nil {
			log.Printf("cover %s: %v", hash32(uri), err)
		}
	}()
	return w
}

// refused is whether a cover's download failed in a way that would repeat: Yandex answered that it
// has no such picture, or sent more than a cover's worth. Anything else is the network's doing.
func refused(err error) bool {
	var status *yandex.StatusError
	if errors.As(err, &status) {
		return status.Status >= 400 && status.Status < 500 && status.Status != 408 && status.Status != 429
	}
	var tooBig yandex.WriteError
	return errors.As(err, &tooBig)
}

// rowFile is the file Q2 Pod looks for row's cover in.
func (cv *covers) rowFile(row q2spot.Row) string {
	return filepath.Join(cv.art, artKey(row.URI, row.Context)+".jpg")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// asJPEG is b as a JPEG of at most artMaxPx either way, which Q2 Pod shows. Yandex's own covers
// come as JPEGs and are kept as they are; the covers people give their playlists come as PNGs and
// are turned into JPEGs.
func asJPEG(b []byte) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	switch {
	case err != nil:
		return nil, fmt.Errorf("not a picture: %w", err)
	case cfg.Width > artMaxPx || cfg.Height > artMaxPx:
		return nil, fmt.Errorf("%dx%d, over %d px", cfg.Width, cfg.Height, artMaxPx)
	case format == "jpeg":
		return b, nil
	case format != "png":
		return nil, fmt.Errorf("a %s picture", format)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// partSeq numbers unfinished files, so two writers of one path never share one.
var partSeq atomic.Uint64

// partName is a new name for an unfinished path, beside it: path.<n>.part.
func partName(path string) string { return fmt.Sprintf("%s.%d.part", path, partSeq.Add(1)) }

// writeNew writes b to a file at path that it makes itself, never one already there (which could
// be a link to a cover other rows show). A failed write leaves nothing behind.
func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

// writeWhole writes b to path whole: beside it first, then renamed into place. A failure leaves
// no unfinished file: /tmp is the Q2's memory, and trimDir passes over unfinished files.
func writeWhole(path string, b []byte) error {
	part := partName(path)
	if err := writeNew(part, b); err != nil {
		return err
	}
	if err := os.Rename(part, path); err != nil {
		os.Remove(part)
		return err
	}
	return nil
}

// linkFile is os.Link; a test stands in for another reply linking at the same moment.
var linkFile = os.Link

// place puts src at dst whole: linked beside it (or, where a link can't be made, copied into a file
// of its own), then renamed into place.
func place(src, dst string) error {
	if have, err := os.Stat(dst); err == nil {
		if want, err := os.Stat(src); err == nil && os.SameFile(have, want) {
			return nil // already this cover
		}
	}
	part := partName(dst)
	// Linux's rename does nothing when part and dst are already links to one file (another reply
	// placed the same cover a moment ago) and leaves part, so part is removed after it either way.
	defer func() { os.Remove(part) }()
	if linkFile(src, part) != nil {
		b, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		part = partName(dst) // a file of its own: the name tried may hold another's link
		if err := writeNew(part, b); err != nil {
			return err
		}
	}
	return os.Rename(part, dst)
}

// trimDir removes dir's oldest files until it holds at most max, never one keep names.
func trimDir(dir string, max int, keep map[string]bool) {
	es, err := os.ReadDir(dir)
	if err != nil || len(es) <= max {
		return
	}
	type file struct {
		name string
		at   time.Time
	}
	var fs []file
	for _, e := range es {
		if info, err := e.Info(); err == nil && !strings.HasSuffix(e.Name(), ".part") {
			fs = append(fs, file{e.Name(), info.ModTime()})
		}
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].at.Before(fs[j].at) })
	for n := len(fs); n > max && len(fs) > 0; fs = fs[1:] {
		if !keep[fs[0].name] {
			os.Remove(filepath.Join(dir, fs[0].name))
			n--
		}
	}
}
