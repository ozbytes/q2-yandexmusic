package yandex

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/tlsroots"
)

// The expected values were computed with the Python SDK's algorithms.
func TestFileInfoSign(t *testing.T) {
	if got := fileInfoSign("1700000000", "123:456", "lossless", []string{"flac", "mp3"}, "raw"); got != "cY1pNUcmxj6NqqqpkG8sTTFr7cQmfZqPeT2wcuVw0LA" {
		t.Errorf("lossless: %s", got)
	}
	if got := fileInfoSign("1700000000", "123:456", "hq", []string{"mp3"}, "raw"); got != "XpsuLfXJQmjJwyF3duHjUkPukjQySFzkcOnfT/4YrCE" {
		t.Errorf("hq: %s", got)
	}
}

func TestMP3Sign(t *testing.T) {
	if got := mp3Sign("/path/to/file", "sss"); got != "b4abdf4a741b8cf175412a29effe5495" {
		t.Fatal(got)
	}
}

var song = Track{ID: "10", AlbumID: "20"}

func TestAudioURLFileInfo(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/get-file-info", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("trackId") != "10:20" || q.Get("quality") != "lossless" || q.Get("codecs") != "flac-mp4,flac,mp3" ||
			q.Get("transports") != "raw" || len(q.Get("sign")) != 43 || q.Get("ts") == "" ||
			r.Header.Get("X-Yandex-Music-Client") != DesktopClient || r.Header.Get("Authorization") != "OAuth tok" {
			t.Errorf("query %v headers %v", q, r.Header)
		}
		w.Write([]byte(`{"result":{"downloadInfo":{"url":"https://cdn.example/x.flac","codec":"flac","bitrate":0}}}`))
	})
	a, err := fake(t, "tok", "en", mux).AudioURL(context.Background(), song, "lossless")
	if err != nil || a != (Audio{URL: "https://cdn.example/x.flac", Codec: "flac"}) {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestAudioURLHQ(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/get-file-info", func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("quality") != "hq" || q.Get("codecs") != "mp3" {
			t.Errorf("query %v", q)
		}
		w.Write([]byte(`{"result":{"downloadInfo":{"url":"https://cdn.example/x.mp3","codec":"mp3","bitrate":320}}}`))
	})
	if a, err := fake(t, "tok", "en", mux).AudioURL(context.Background(), song, "hq"); err != nil || a.Codec != "mp3" {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestAudioURLFallback(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/get-file-info", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		w.Write([]byte(`{"error":"bad-request"}`))
	})
	mux.HandleFunc("/api.music.yandex.net/tracks/10/download-info", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"result":[{"codec":"mp3","bitrateInKbps":192,"preview":false,"downloadInfoUrl":"https://storage.example/di"},` +
			`{"codec":"mp3","bitrateInKbps":320,"preview":true,"downloadInfoUrl":"https://storage.example/preview"},` +
			`{"codec":"mp3","bitrateInKbps":320,"preview":false,"downloadInfoUrl":"https://storage.example/di320"}]}`))
	})
	mux.HandleFunc("/storage.example/di320", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the token went to the storage host")
		}
		w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><download-info><host>h.example</host><path>/path/to/file</path><ts>abc</ts><region>-1</region><s>sss</s></download-info>`))
	})
	a, err := fake(t, "tok", "en", mux).AudioURL(context.Background(), song, "lossless")
	want := Audio{URL: "https://h.example/get-mp3/b4abdf4a741b8cf175412a29effe5495/abc/path/to/file", Codec: "mp3"}
	if err != nil || a != want {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestAudioURLNoFallbackOffline(t *testing.T) {
	if _, err := New("tok", "en", failing{}).AudioURL(context.Background(), song, "hq"); !IsNoNetwork(err) {
		t.Fatalf("err %v", err)
	}
}

func TestDownload(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 10000)
	mux := http.NewServeMux()
	mux.HandleFunc("/cdn.example/ok", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the token went to the CDN")
		}
		w.Write(data)
	})
	mux.HandleFunc("/cdn.example/short", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10000")
		w.Write(data[:5000])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler) // drop the connection part way
	})
	c := fake(t, "tok", "en", mux)
	var b bytes.Buffer
	n, err := c.Download(context.Background(), "https://cdn.example/ok", &b)
	if err != nil || n != 10000 || !bytes.Equal(b.Bytes(), data) {
		t.Fatalf("n %d err %v", n, err)
	}
	if _, err := c.Download(context.Background(), "https://cdn.example/short", &bytes.Buffer{}); !IsNoNetwork(err) {
		t.Fatalf("short: %v", err)
	}
}

// get-file-info is signed at the clock's time, which on a Q2 whose clock was never set is
// tlsroots' corrected time; tests fix it.
func TestFileInfoUsesClock(t *testing.T) {
	clock = func() time.Time { return time.Unix(1700000000, 0) }
	defer func() { clock = tlsroots.Now }()
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/get-file-info", func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("ts") != "1700000000" || q.Get("sign") != "XpsuLfXJQmjJwyF3duHjUkPukjQySFzkcOnfT/4YrCE" {
			t.Errorf("ts %s sign %s", q.Get("ts"), q.Get("sign"))
		}
		w.Write([]byte(`{"result":{"downloadInfo":{"url":"https://cdn.example/x.mp3","codec":"mp3"}}}`))
	})
	fake(t, "tok", "en", mux).AudioURL(context.Background(), Track{ID: "123", AlbumID: "456"}, "hq")
}

// A refused get-file-info (403, say for a signature Yandex no longer takes) still falls back to
// the older MP3 link while the sign-in itself is good.
func TestAudioURLFallbackOn403(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/get-file-info", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
	})
	mux.HandleFunc("/api.music.yandex.net/tracks/10/download-info", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"result":[{"codec":"mp3","bitrateInKbps":320,"preview":false,"downloadInfoUrl":"https://storage.example/di"}]}`))
	})
	mux.HandleFunc("/storage.example/di", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<download-info><host>h.example</host><path>/p</path><ts>t</ts><s>s</s></download-info>`))
	})
	if a, err := fake(t, "tok", "en", mux).AudioURL(context.Background(), song, "hq"); err != nil || a.Codec != "mp3" {
		t.Fatalf("%+v %v", a, err)
	}
}

// A card error while downloading is reported as the card's, not as the network.
func TestDownloadCardError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/cdn.example/ok", func(w http.ResponseWriter, r *http.Request) { w.Write(make([]byte, 1000)) })
	_, err := fake(t, "tok", "en", mux).Download(context.Background(), "https://cdn.example/ok", failWriter{})
	var we WriteError
	if !errors.As(err, &we) || IsNoNetwork(err) {
		t.Fatalf("err %v", err)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, WriteError{Err: errors.New("card full")} }

// Yandex's lossless comes as FLAC in MP4; asked for lossless, a song without it comes as MP3.
func TestAudioURLLossless(t *testing.T) {
	codec := "flac-mp4"
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/get-file-info", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"result":{"downloadInfo":{"url":"https://cdn.example/x","codec":"` + codec + `"}}}`))
	})
	c := fake(t, "tok", "en", mux)
	if a, err := c.AudioURL(context.Background(), song, "lossless"); err != nil || a.Codec != "flac-mp4" {
		t.Fatalf("%+v %v", a, err)
	}
	codec = "mp3"
	if a, err := c.AudioURL(context.Background(), song, "lossless"); err != nil || a.Codec != "mp3" {
		t.Fatalf("%+v %v", a, err)
	}
}

// DownloadSized tells the caller the file's length before the first byte reaches the writer, so a
// progress bar can be drawn from the start.
func TestDownloadSized(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 4000)
	mux := http.NewServeMux()
	mux.HandleFunc("/cdn.example/ok", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4000")
		w.Write(data)
	})
	c := fake(t, "tok", "en", mux)
	var calls []int64
	w := &firstByteWriter{onFirst: func() {
		if len(calls) != 1 {
			t.Errorf("a byte arrived after %d size calls", len(calls))
		}
	}}
	n, err := c.DownloadSized(context.Background(), "https://cdn.example/ok", w, func(total int64) { calls = append(calls, total) })
	if err != nil || n != 4000 || w.n != 4000 {
		t.Fatalf("n %d written %d err %v", n, w.n, err)
	}
	if len(calls) != 1 || calls[0] != 4000 {
		t.Fatalf("size calls %v", calls)
	}
}

// firstByteWriter counts what it is given and says when the first bytes arrive.
type firstByteWriter struct {
	n       int
	onFirst func()
}

func (f *firstByteWriter) Write(p []byte) (int, error) {
	if f.n == 0 {
		f.onFirst()
	}
	f.n += len(p)
	return len(p), nil
}
