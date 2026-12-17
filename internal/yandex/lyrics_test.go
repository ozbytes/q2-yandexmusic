package yandex

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// The expected value was computed with the Python SDK's get_sign_request.
func TestLyricsSign(t *testing.T) {
	if got := lyricsSign("1710808", "1700000000"); got != "A4+s5j7SYbqvepB4IXkp+y3B1ChxolE6FpXJm5bWyF4=" {
		t.Fatal(got)
	}
}

func TestTrackLyricsInfo(t *testing.T) {
	var with, without trackJSON
	json.Unmarshal([]byte(`{"id":"1","lyricsInfo":{"hasAvailableSyncLyrics":true,"hasAvailableTextLyrics":true}}`), &with)
	json.Unmarshal([]byte(`{"id":"2"}`), &without)
	if a := with.track(); !a.SyncLyrics || !a.TextLyrics {
		t.Fatalf("with lyricsInfo: %+v", a)
	}
	if b := without.track(); b.SyncLyrics || b.TextLyrics {
		t.Fatalf("without lyricsInfo: %+v", b)
	}
}

// lyricsServer answers track 5's lyrics request in the given format with body, and counts requests.
func lyricsServer(t *testing.T, format, body string, status int) (*Client, *atomic.Int32) {
	t.Helper()
	fixed := time.Unix(1700000000, 0)
	old := clock
	clock = func() time.Time { return fixed }
	t.Cleanup(func() { clock = old })
	var n atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/tracks/5/lyrics", func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		q := r.URL.Query()
		ts := strconv.FormatInt(fixed.Unix(), 10)
		if q.Get("format") != format || q.Get("timeStamp") != ts || q.Get("sign") != lyricsSign("5", ts) ||
			r.Header.Get("Authorization") != "OAuth tok" {
			t.Errorf("query %v", q)
		}
		w.Write([]byte(`{"result":{"downloadUrl":"https://lyrics.example/l/5"}}`))
	})
	mux.HandleFunc("/lyrics.example/l/5", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the token went to the lyrics file's host")
		}
		w.Write([]byte(body))
	})
	return fake(t, "tok", "en", mux), &n
}

func TestLyricsLRC(t *testing.T) {
	c, _ := lyricsServer(t, "LRC", "\xef\xbb\xbf[00:01.00] One\r\n[00:02.50] Two\r\n\r\n", 0)
	got, err := c.Lyrics(context.Background(), Track{ID: "5", SyncLyrics: true, TextLyrics: true})
	if err != nil || got != "[00:01.00] One\n[00:02.50] Two" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestLyricsText(t *testing.T) {
	c, _ := lyricsServer(t, "TEXT", "One\nTwo\n", 0)
	got, err := c.Lyrics(context.Background(), Track{ID: "5", TextLyrics: true})
	if err != nil || got != "One\nTwo" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestLyricsNone(t *testing.T) {
	c, n := lyricsServer(t, "LRC", "x", 0)
	got, err := c.Lyrics(context.Background(), Track{ID: "5"})
	if err != nil || got != "" || n.Load() != 0 {
		t.Fatalf("%q %v, %d requests", got, err, n.Load())
	}
}

func TestLyricsRefused(t *testing.T) {
	c, _ := lyricsServer(t, "LRC", "", 403)
	if _, err := c.Lyrics(context.Background(), Track{ID: "5", SyncLyrics: true}); err == nil {
		t.Fatal("no error for a refused request")
	}
}

// Lyrics longer than Q2 Pod reads are cut at a line's end, never inside a character.
func TestLyricsCut(t *testing.T) {
	line := "[00:00.00] " + strings.Repeat("ж", 50) + "\n"
	c, _ := lyricsServer(t, "LRC", strings.Repeat(line, 70000/len(line)+1), 0)
	got, err := c.Lyrics(context.Background(), Track{ID: "5", SyncLyrics: true})
	if err != nil || len(got) > LyricsMax || !utf8.ValidString(got) || !strings.HasSuffix(got, "ж") {
		t.Fatalf("%d bytes, valid %v, err %v, ends %q", len(got), utf8.ValidString(got), err, got[max(0, len(got)-4):])
	}
}

// Lyrics cut short on the way in are still cut at a line's end, even when dropping Windows line
// ends or a byte order mark brings them back under LyricsMax.
func TestLyricsCutCRLFAndBOM(t *testing.T) {
	line := "[00:00.00] " + strings.Repeat("ж", 50) + "\r\n"
	for name, body := range map[string]string{
		"crlf": strings.Repeat(line, 70000/len(line)+1),
		"bom":  "\xef\xbb\xbf" + strings.Repeat(strings.TrimSuffix(line, "\r\n")+"\n", 70000/len(line)+1),
	} {
		c, _ := lyricsServer(t, "LRC", body, 0)
		got, err := c.Lyrics(context.Background(), Track{ID: "5", SyncLyrics: true})
		if err != nil || len(got) > LyricsMax || !utf8.ValidString(got) || !strings.HasSuffix(got, "ж") {
			t.Errorf("%s: %d bytes, valid %v, err %v, ends %q", name, len(got), utf8.ValidString(got), err, got[max(0, len(got)-4):])
		}
	}
}
