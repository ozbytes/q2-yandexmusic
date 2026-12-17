//go:build live

package yandex

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	flac "github.com/go-flac/go-flac"

	"github.com/ozbytes/q2-yandexmusic/internal/mp4flac"
)

// TestLive checks My Wave against the real Yandex Music with a real sign-in. It runs only with
// -tags live and Q2_LIVE_TOKEN_FILE naming a file with the token, which it never prints, nor the
// song's link (it is signed).
func TestLive(t *testing.T) {
	b, err := os.ReadFile(os.Getenv("Q2_LIVE_TOKEN_FILE"))
	if err != nil {
		t.Skip("set Q2_LIVE_TOKEN_FILE")
	}
	c := New(strings.TrimSpace(string(b)), "ru", nil)
	ctx := context.Background()
	a, err := c.Account(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("account: plus %v, service available %v", a.HasPlus, a.ServiceAvailable)
	wv, err := c.WaveStart(ctx, []string{"user:onyourwave"})
	if err != nil || len(wv.Tracks) == 0 {
		t.Fatalf("wave: %d songs, %v", len(wv.Tracks), err)
	}
	tr := wv.Tracks[0]
	t.Logf("first song: %s — %s (%s), %v, cover %v", tr.Title, tr.ArtistLine(), tr.Album, tr.Duration, tr.CoverURI != "")
	for _, q := range []string{"lossless", "hq"} {
		au, err := c.AudioURL(ctx, tr, q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		var buf bytes.Buffer
		n, err := c.Download(ctx, au.URL, &limit{&buf, 64 << 10})
		var we WriteError
		if err != nil && !errors.As(err, &we) && n < 64<<10 {
			t.Fatalf("%s download: %d bytes, %v", q, n, err)
		}
		t.Logf("%s: codec %s, first bytes %q, got %d bytes", q, au.Codec, buf.Bytes()[:4], buf.Len())
	}
	// Lossless, with Plus: the whole first song through the converter, then parsed as FLAC.
	if a.HasPlus {
		for _, tr := range wv.Tracks {
			au, err := c.AudioURL(ctx, tr, "lossless")
			if err != nil || au.Codec != "flac-mp4" {
				continue // this song has no lossless version
			}
			path := filepath.Join(t.TempDir(), "song.flac")
			out, _ := os.Create(path)
			pr, pw := io.Pipe()
			go func() { _, err := c.Download(ctx, au.URL, pw); pw.CloseWithError(err) }()
			n, err := mp4flac.Convert(pr, out, nil)
			out.Close()
			if err != nil {
				t.Fatalf("lossless convert: %v", err)
			}
			f, err := flac.ParseFile(path)
			if err != nil || f.Meta[0].Type != flac.StreamInfo {
				t.Fatalf("lossless parse: %v", err)
			}
			t.Logf("lossless: %s, %.1f MB of FLAC, parsed", tr.Title, float64(n)/1e6)
			break
		}
	}
	// Like one song not already liked, check, then remove the like: the account ends as it was.
	liked, err := c.LikedTracks(ctx, a.UID)
	if err != nil {
		t.Fatalf("liked: %v", err)
	}
	has := func(ids []string, id string) bool {
		for _, x := range ids {
			if x == id {
				return true
			}
		}
		return false
	}
	for _, tr := range wv.Tracks {
		if has(liked, tr.ID) {
			continue
		}
		if err := c.SetLike(ctx, a.UID, tr, true); err != nil {
			t.Fatalf("like: %v", err)
		}
		after, _ := c.LikedTracks(ctx, a.UID)
		if err := c.SetLike(ctx, a.UID, tr, false); err != nil {
			t.Fatalf("unlike: %v (song %s left liked)", err, tr.ID)
		}
		final, _ := c.LikedTracks(ctx, a.UID)
		if !has(after, tr.ID) || has(final, tr.ID) {
			t.Fatalf("liked after like %v, after unlike %v", has(after, tr.ID), has(final, tr.ID))
		}
		t.Logf("likes: %d liked songs; liked and unliked %q, back as it was", len(liked), tr.Title)
		break
	}
	// Stage 4's lists: the chart, personal playlists, search, an album, liked albums.
	chart, err := c.Chart(ctx)
	if err != nil || len(chart) == 0 {
		t.Fatalf("chart: %d songs, %v", len(chart), err)
	}
	personal, err := c.PersonalPlaylists(ctx)
	if err != nil {
		t.Fatalf("personal: %v", err)
	}
	found, err := c.Search(ctx, "kino", "all", 0)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	rock, err := c.Search(ctx, "русский рок", "playlist", 0)
	if err != nil || len(rock.Playlists) == 0 {
		t.Fatalf("playlist search: %v", err)
	}
	pl, title, err := c.PlaylistTracks(ctx, rock.Playlists[0].Owner, rock.Playlists[0].Kind, 1000)
	if err != nil || len(pl) == 0 || title == "" {
		t.Fatalf("playlist %q: %d songs, %v", title, len(pl), err)
	}
	album, err := c.AlbumTracks(ctx, chart[0].AlbumID)
	if err != nil || len(album) == 0 {
		t.Fatalf("album: %d songs, %v", len(album), err)
	}
	likedAlbums, err := c.LikedAlbums(ctx, a.UID)
	if err != nil {
		t.Fatalf("liked albums: %v", err)
	}
	books := 0
	for _, al := range likedAlbums {
		if al.Book {
			books++
		}
	}
	t.Logf("lists: chart %d (first %q), personal %d, search kino best %s %q (songs %d), playlist %q %d songs, album %d songs, liked albums %d (%d books)",
		len(chart), chart[0].Title, len(personal), found.Best, found.BestArtist.Name, found.Totals["track"],
		rock.Playlists[0].Title, len(pl), len(album), len(likedAlbums), books)
	if err := c.WaveFeedback(ctx, wv.SessionID, wv.BatchID, WaveEvent{Type: "radioStarted"}); err != nil {
		t.Fatalf("feedback: %v", err)
	}
	t.Log("feedback: ok")
}

type limit struct {
	b   *bytes.Buffer
	max int
}

func (l *limit) Write(p []byte) (int, error) {
	if l.b.Len()+len(p) > l.max {
		p = p[:l.max-l.b.Len()]
		l.b.Write(p)
		return len(p), WriteError{Err: errors.New("enough")}
	}
	return l.b.Write(p)
}

// TestLiveCovers checks that the lists' rows have cover addresses and that each kind's cover comes
// as a picture of at most 128 px at the size the app asks for: Yandex's own covers are JPEGs, and the
// covers people give their playlists are PNGs, which the app turns into JPEGs. It reads only; it changes nothing.
func TestLiveCovers(t *testing.T) {
	b, err := os.ReadFile(os.Getenv("Q2_LIVE_TOKEN_FILE"))
	if err != nil {
		t.Skip("set Q2_LIVE_TOKEN_FILE")
	}
	c := New(strings.TrimSpace(string(b)), "ru", nil)
	ctx := context.Background()
	found, err := c.Search(ctx, "kino", "all", 0)
	if err != nil {
		t.Fatal(err)
	}
	rock, err := c.Search(ctx, "русский рок", "playlist", 0)
	if err != nil {
		t.Fatal(err)
	}
	personal, err := c.PersonalPlaylists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var artistAlbums []Album
	if len(found.Artists) > 0 {
		if artistAlbums, err = c.ArtistAlbums(ctx, found.Artists[0].ID); err != nil {
			t.Fatal(err)
		}
	}
	chart, err := c.Chart(ctx)
	if err != nil || len(chart) == 0 {
		t.Fatalf("chart: %v", err)
	}
	count := func(what string, uris []string) {
		n := 0
		for _, u := range uris {
			if u != "" {
				n++
			}
		}
		t.Logf("%s: %d of %d have a cover", what, n, len(uris))
		for _, u := range uris {
			if u == "" {
				continue
			}
			var buf bytes.Buffer
			if _, err := c.Download(ctx, CoverURL(u, "100x100"), &limit{&buf, 256 << 10}); err != nil {
				t.Errorf("%s cover: %v", what, err)
				return
			}
			cfg, format, err := image.DecodeConfig(bytes.NewReader(buf.Bytes()))
			if err != nil || cfg.Width > 128 || cfg.Height > 128 {
				t.Errorf("%s cover: %d bytes, %dx%d, %v", what, buf.Len(), cfg.Width, cfg.Height, err)
				return
			}
			t.Logf("%s cover: %s %dx%d, %d bytes", what, format, cfg.Width, cfg.Height, buf.Len())
			return
		}
	}
	var uris []string
	for _, a := range found.Artists {
		uris = append(uris, a.CoverURI)
	}
	count("search artists", uris)
	uris = nil
	for _, a := range append(found.Albums, artistAlbums...) {
		uris = append(uris, a.CoverURI)
	}
	count("albums", uris)
	uris = nil
	for _, p := range append(rock.Playlists, personal...) {
		uris = append(uris, p.CoverURI)
	}
	count("playlists", uris)
	uris = nil
	for _, s := range chart {
		uris = append(uris, s.CoverURI)
	}
	count("songs", uris)
	ids := 0
	for _, s := range chart {
		if len(s.ArtistIDs) > 0 && s.ArtistIDs[0] != "" {
			ids++
		}
	}
	t.Logf("songs with an artist id: %d of %d", ids, len(chart))
}

// TestLiveSaving checks what saving to the card needs from Yandex: an album's songs name an album
// artist and a disc of at least 1, and a song's download says its size before the first byte. It
// reads only; it changes nothing on the account, and it prints neither the token nor the song's link.
func TestLiveSaving(t *testing.T) {
	b, err := os.ReadFile(os.Getenv("Q2_LIVE_TOKEN_FILE"))
	if err != nil {
		t.Skip("set Q2_LIVE_TOKEN_FILE")
	}
	c := New(strings.TrimSpace(string(b)), "ru", nil)
	ctx := context.Background()
	found, err := c.Search(ctx, "kino", "album", 0)
	if err != nil || len(found.Albums) == 0 {
		t.Fatalf("search: %d albums, %v", len(found.Albums), err)
	}
	songs, err := c.AlbumTracks(ctx, found.Albums[0].ID)
	if err != nil || len(songs) == 0 {
		t.Fatalf("album: %d songs, %v", len(songs), err)
	}
	for _, s := range songs {
		if s.AlbumArtist == "" || s.Disc < 1 {
			t.Errorf("song %q: album artist %q, disc %d", s.Title, s.AlbumArtist, s.Disc)
		}
	}
	t.Logf("first song: album artist %q, disc %d, number %d", songs[0].AlbumArtist, songs[0].Disc, songs[0].Number)
	a, err := c.AudioURL(ctx, songs[0], "hq")
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	// Stop at the first byte: only the reply's headers are wanted, not the song.
	_, err = c.DownloadSized(cancelled, a.URL, stopWriter{cancel}, func(n int64) { total = n })
	if total <= 0 {
		t.Fatalf("download size %d (%v)", total, err)
	}
	t.Logf("download size: %d bytes, codec %s", total, a.Codec)
}

// stopWriter calls stop at the first write and refuses the bytes.
type stopWriter struct{ stop func() }

func (s stopWriter) Write([]byte) (int, error) {
	s.stop()
	return 0, WriteError{Err: errors.New("stopped")}
}
