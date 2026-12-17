package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"os"
	"sync"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/mp4flac"
	"github.com/ozbytes/q2-yandexmusic/internal/tags"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// progressEvery is the shortest time between two calls to a fetch's progress function.
const progressEvery = 100 * time.Millisecond

// counter counts the bytes written through it and tells progress about them, at most once every
// progressEvery; finish makes the last call, which always goes out. It also takes the total, from the
// download's first reply.
type counter struct {
	w        io.Writer
	progress func(done, total int64)

	mu          sync.Mutex
	done, total int64
	last        time.Time
}

func (c *counter) setTotal(n int64) {
	c.mu.Lock()
	c.total = max(n, 0) // -1, a size Yandex didn't say, is reported as 0
	c.mu.Unlock()
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if c.progress != nil && n > 0 {
		c.mu.Lock()
		c.done += int64(n)
		call := time.Since(c.last) >= progressEvery
		if call {
			c.last = time.Now()
		}
		done, total := c.done, c.total
		c.mu.Unlock()
		if call {
			c.progress(done, total)
		}
	}
	return n, err
}

func (c *counter) finish() {
	if c.progress == nil {
		return
	}
	c.mu.Lock()
	done, total := c.done, c.total
	c.mu.Unlock()
	c.progress(done, total)
}

// fetchSong downloads t at quality, tagged with info and its cover, to part + "." + ext + ".part",
// and returns ext; the caller renames the file once it is where it belongs. part is the song's path
// without its extension. The stream and saving to the card both fetch this way. The cover is the
// 400x400 one, left out when it takes longer than coverWait; the lyrics, when Yandex has them, come
// alongside and are left out when they aren't in lyricsGrace after the cover. progress, when set, is told the bytes
// downloaded and the song's size (0 when Yandex doesn't say), at most ten times a second and once
// more when the download ends. A lossless song whose MP4 can't be converted returns mp4flac.ErrLayout
// or mp4flac.ErrNotFLAC, and the caller may fetch it as MP3. On any failure no file is left.
func fetchSong(ctx context.Context, c *yandex.Client, t yandex.Track, quality string, info tags.Info, part string,
	progress func(done, total int64)) (ext string, err error) {
	start := time.Now()
	// The cover comes alongside the link, each a round trip that through a VPN takes seconds; one that
	// takes longer than coverWait is left out rather than holding the song up.
	cover := make(chan []byte, 1)
	go func() {
		u := t.CoverURL("400x400")
		if u == "" {
			cover <- nil
			return
		}
		cctx, cancel := context.WithTimeout(ctx, coverWait)
		defer cancel()
		var b bytes.Buffer
		if _, err := c.Download(cctx, u, &limitWriter{&b, coverMax}); err != nil {
			cover <- nil
			return
		}
		cover <- b.Bytes()
	}()
	// The lyrics come alongside too, never holding the song up more than lyricsGrace past the cover.
	lyrics := make(chan string, 1)
	go func() {
		lctx, cancel := context.WithTimeout(ctx, lyricsWait)
		defer cancel()
		text, err := c.Lyrics(lctx, t)
		if err != nil && ctx.Err() == nil {
			log.Printf("stream: lyrics for song %s: %v", t.ID, err)
		}
		lyrics <- text
	}()
	a, err := c.AudioURL(ctx, t, quality)
	linked := time.Now()
	if err != nil {
		<-cover
		return "", err
	}
	info.Cover = <-cover
	select {
	case info.Lyrics = <-lyrics:
	case <-time.After(lyricsGrace):
	}
	covered := time.Now()

	ext = a.Codec
	if ext == "flac-mp4" {
		ext = "flac" // converted as it downloads
	}
	path := part + "." + ext + ".part"
	f, err := os.Create(path)
	if err != nil {
		return "", yandex.WriteError{Err: err}
	}
	// An MP3 is written in one pass, its tag ahead of the audio as it arrives; a FLAC is tagged after.
	var head []byte
	if a.Codec == "mp3" {
		if head, err = tags.ID3(info); err != nil {
			log.Printf("stream: tagging song %s: %v", t.ID, err) // it still plays, as its file name
			head = nil
		}
	}
	if _, err = f.Write(head); err != nil {
		err = yandex.WriteError{Err: err}
	}
	var n int64
	var count *counter
	switch {
	case err != nil:
	case a.Codec == "flac-mp4":
		count = &counter{progress: progress}
		n, err = downloadLossless(ctx, c, a.URL, f, info, count)
	default:
		count = &counter{w: cardWriter{f}, progress: progress}
		n, err = c.DownloadSized(ctx, a.URL, count, count.setTotal)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return "", err
	}
	if count != nil {
		count.finish()
	}
	if a.Codec == "flac" {
		if err := tags.WriteContext(ctx, path, info); err != nil && ctx.Err() == nil {
			log.Printf("stream: tagging song %s: %v", t.ID, err)
		}
	}
	if err := ctx.Err(); err != nil { // stopping: leave nothing half done on the card
		os.Remove(path)
		return "", err
	}
	log.Printf("stream: song %s (%s, %.1f MB): link %.1fs, cover %.1fs, audio %.1fs, all %.1fs", t.ID, a.Codec,
		float64(n)/1e6, linked.Sub(start).Seconds(), covered.Sub(start).Seconds(), time.Since(covered).Seconds(),
		time.Since(start).Seconds())
	return ext, nil
}

// downloadLossless fetches a lossless song, FLAC in an MP4, and writes it to f as a plain FLAC
// with info's tags, in the one pass: the download feeds the converter through a pipe. count, whose
// writer is left unset, counts the downloaded bytes for progress.
func downloadLossless(ctx context.Context, c *yandex.Client, url string, f *os.File, info tags.Info, count *counter) (int64, error) {
	extra, err := tags.FLACBlocks(info)
	if err != nil {
		log.Printf("stream: tagging: %v", err)
		extra = nil
	}
	pr, pw := io.Pipe()
	count.w = pw
	downloaded := make(chan error, 1)
	go func() {
		_, err := c.DownloadSized(ctx, url, count, count.setTotal)
		pw.CloseWithError(err)
		downloaded <- err
	}()
	n, cerr := mp4flac.Convert(pr, cardWriter{f}, extra)
	pr.CloseWithError(errConverted) // a download still writing stops
	derr := <-downloaded
	var we yandex.WriteError
	switch {
	case cerr == nil:
		return n, derr
	case errors.Is(cerr, mp4flac.ErrLayout), errors.Is(cerr, mp4flac.ErrNotFLAC), errors.As(cerr, &we):
		return n, cerr // the MP4 or the card, not the network
	case derr != nil:
		return n, derr // the download failed, which cut the conversion short
	}
	return n, cerr
}
