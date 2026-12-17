package yandex

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"
)

const waveReply = `{"result":{"radioSessionId":"s1","batchId":"b1","sequence":[{"type":"track","track":{"id":"10","title":"Song","artists":[{"name":"A"},{"name":"B"}],"albums":[{"id":20,"title":"Alb","year":2023,"trackPosition":{"index":4}}],"coverUri":"avatars.yandex.net/x/%%","durationMs":185000}}]}}`

func TestWaveStart(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/rotor/session/new", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" ||
			string(body) != `{"seeds":["user:onyourwave"],"includeTracksInResponse":true}` ||
			r.Header.Get("Authorization") != "OAuth tok" {
			t.Errorf("%s %q %s %q", r.Method, r.Header.Get("Content-Type"), body, r.Header.Get("Authorization"))
		}
		w.Write([]byte(waveReply))
	})
	wv, err := fake(t, "tok", "en", mux).WaveStart(context.Background(), []string{"user:onyourwave"})
	if err != nil {
		t.Fatal(err)
	}
	if wv.SessionID != "s1" || wv.BatchID != "b1" || len(wv.Tracks) != 1 {
		t.Fatalf("%+v", wv)
	}
	tr := wv.Tracks[0]
	if tr.Key() != "10:20" || tr.ArtistLine() != "A, B" || tr.Title != "Song" || tr.Album != "Alb" ||
		tr.Number != 4 || tr.Year != 2023 || tr.Duration != 185*time.Second ||
		tr.CoverURL("400x400") != "https://avatars.yandex.net/x/400x400" {
		t.Fatalf("%+v key %s", tr, tr.Key())
	}
}

func TestTrackNumericID(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/rotor/session/new", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"result":{"radioSessionId":"s1","batchId":"b1","sequence":[{"track":{"id":10,"title":"T"}}]}}`))
	})
	wv, err := fake(t, "tok", "en", mux).WaveStart(context.Background(), []string{"user:onyourwave"})
	if err != nil || wv.Tracks[0].ID != "10" || wv.Tracks[0].Key() != "10" || wv.Tracks[0].CoverURL("1x1") != "" {
		t.Fatalf("%+v %v", wv, err)
	}
}

func TestWaveMore(t *testing.T) {
	unknown := false
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/rotor/session/s1/tracks", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"queue":["10:20"]}` {
			t.Errorf("body %s", body)
		}
		if unknown {
			w.Write([]byte(`{"result":{"unknownSession":true}}`))
			return
		}
		w.Write([]byte(waveReply))
	})
	c := fake(t, "tok", "en", mux)
	wv, err := c.WaveMore(context.Background(), "s1", []string{"10:20"})
	if err != nil || len(wv.Tracks) != 1 || wv.BatchID != "b1" {
		t.Fatalf("%+v %v", wv, err)
	}
	unknown = true
	if _, err := c.WaveMore(context.Background(), "s1", []string{"10:20"}); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("err %v", err)
	}
}

func TestWaveFeedback(t *testing.T) {
	var got []string
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/rotor/session/s1/feedback", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, string(body))
		w.Write([]byte(`{"result":"ok"}`))
	})
	c := fake(t, "tok", "en", mux)
	at := time.Date(2026, 11, 20, 10, 0, 0, 123e6, time.UTC)
	for _, ev := range []WaveEvent{
		{Type: "skip", TrackID: "10:20", Played: 42500 * time.Millisecond, At: at},
		{Type: "radioStarted", At: at},
		{Type: "trackStarted", TrackID: "10:20", At: at},
		{Type: "dislike", TrackID: "10:20", Played: 7 * time.Second, At: at},
	} {
		if err := c.WaveFeedback(context.Background(), "s1", "b1", ev); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		`{"event":{"type":"skip","timestamp":"2026-11-20T10:00:00.123Z","trackId":"10:20","totalPlayedSeconds":42.5},"batchId":"b1"}`,
		`{"event":{"type":"radioStarted","timestamp":"2026-11-20T10:00:00.123Z"},"batchId":"b1"}`,
		`{"event":{"type":"trackStarted","timestamp":"2026-11-20T10:00:00.123Z","trackId":"10:20"},"batchId":"b1"}`,
		`{"event":{"type":"dislike","timestamp":"2026-11-20T10:00:00.123Z","trackId":"10:20","totalPlayedSeconds":7},"batchId":"b1"}`,
	}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("event %d:\n got %v\nwant %s", i, got, want[i])
		}
	}
}
