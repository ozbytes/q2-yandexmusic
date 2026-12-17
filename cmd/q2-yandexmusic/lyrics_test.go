package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/bogem/id3v2/v2"
	"github.com/go-flac/flacvorbis"
	flac "github.com/go-flac/go-flac"

	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// lyricSource hands out the fake's songs 1, 2, 3… as having timed lyrics, as Yandex's lists say.
type lyricSource struct{ countSource }

func (s *lyricSource) next(ctx context.Context) (yandex.Track, error) {
	t, err := s.countSource.next(ctx)
	t.SyncLyrics, t.TextLyrics = true, true
	return t, err
}

// usltOf is the lyrics in an MP3's tag, "" for none.
func usltOf(t *testing.T, path string) string {
	t.Helper()
	tag := openSong(t, path)
	defer tag.Close()
	fs := tag.GetFrames(tag.CommonID("Unsynchronised lyrics/text transcription"))
	if len(fs) == 0 {
		return ""
	}
	if len(fs) > 1 {
		t.Fatalf("%d lyrics frames", len(fs))
	}
	return fs[0].(id3v2.UnsynchronisedLyricsFrame).Lyrics
}

func (f *fakeYandex) lyricsCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lyricsRequests
}

func TestStreamedSongHasLyrics(t *testing.T) {
	r := streamRig(t, nil)
	r.d.st.start(&lyricSource{}, nil)
	waitFor(t, "song 1", func() bool { return r.hasSong("001 - ") })
	if got := usltOf(t, filepath.Join(r.session(), "001 - Song 1 [1].mp3")); got != "[00:01.00] Words of song 1" {
		t.Fatalf("lyrics %q", got)
	}
}

// A song saved to the card keeps its lyrics there.
func TestSavedSongHasLyrics(t *testing.T) {
	r := saveRig(t, nil, nil)
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "song 1 saved", func() bool { return r.isSaved("1") })
	if got := usltOf(t, r.albumSong(1)); got != "[00:01.00] Words of song 1" {
		t.Fatalf("lyrics %q", got)
	}
}

// A lossless song gets its lyrics as a LYRICS comment as it converts.
func TestLosslessHasLyrics(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.lossless = true })
	r := streamRig(t, f)
	r.d.st.start(&lyricSource{}, nil)
	waitFor(t, "song 1 as FLAC", func() bool { return r.hasSong("001 - Song 1 [1].flac") })
	fl, err := flac.ParseFile(filepath.Join(r.session(), "001 - Song 1 [1].flac"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range fl.Meta {
		if m.Type == flac.VorbisComment {
			c, _ := flacvorbis.ParseFromMetaDataBlock(*m)
			got, _ = c.Get("LYRICS")
		}
	}
	if len(got) != 1 || got[0] != "[00:01.00] Words of song 1" {
		t.Fatalf("LYRICS %q", got)
	}
}

// A song Yandex sends without lyricsInfo costs no lyrics request.
func TestNoLyricsInfoNoRequest(t *testing.T) {
	f := newFakeYandex(t)
	r := streamRig(t, f)
	r.d.st.start(&countSource{}, nil) // fakeTrack: no lyrics flags
	waitFor(t, "three songs", func() bool { return len(r.songs()) >= 3 })
	if n := f.lyricsCount(); n != 0 {
		t.Fatalf("%d lyrics requests", n)
	}
	if got := usltOf(t, filepath.Join(r.session(), "001 - Song 1 [1].mp3")); got != "" {
		t.Fatalf("lyrics %q", got)
	}
}

// Lyrics that don't come hold the song up no more than lyricsGrace: it starts without them.
func TestSlowLyricsDontHoldSong(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	defer close(gate)
	f.set(func(f *fakeYandex) { f.lyricsHold = gate })
	lyricsGrace = 200 * time.Millisecond
	defer func() { lyricsGrace = time.Second }()
	r := streamRig(t, f)
	start := time.Now()
	r.d.st.start(&lyricSource{}, nil)
	waitFor(t, "song 1", func() bool { return r.hasSong("001 - ") })
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
	if got := usltOf(t, filepath.Join(r.session(), "001 - Song 1 [1].mp3")); got != "" {
		t.Fatalf("lyrics %q", got)
	}
}

// Yandex refusing the lyrics (a wrong clock, say) leaves the song playing and the sign-in alone.
func TestRefusedLyricsSongPlays(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.lyricsStatus = 403 })
	r := streamRig(t, f)
	r.d.st.start(&lyricSource{}, nil)
	waitFor(t, "song 1", func() bool { return r.hasSong("001 - ") })
	if got := usltOf(t, filepath.Join(r.session(), "001 - Song 1 [1].mp3")); got != "" {
		t.Fatalf("lyrics %q", got)
	}
	if s := r.d.authState(); s != authOK {
		t.Fatalf("sign-in %s", authNames[s])
	}
}
