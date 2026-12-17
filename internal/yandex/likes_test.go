package yandex

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestLikedTracks(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/users/7/likes/tracks", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("if-modified-since-revision") != "0" || r.Header.Get("Authorization") != "OAuth tok" {
			t.Errorf("query %v", r.URL.Query())
		}
		w.Write([]byte(`{"result":{"library":{"uid":7,"revision":3,"tracks":[{"id":"10","albumId":"20"},{"id":11,"albumId":"21"}]}}}`))
	})
	ids, err := fake(t, "tok", "en", mux).LikedTracks(context.Background(), 7)
	if err != nil || strings.Join(ids, ",") != "10,11" {
		t.Fatalf("%v %v", ids, err)
	}
}

func TestDislikedTracks(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/users/7/dislikes/tracks", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"result":{"library":{"tracks":[{"id":"12","albumId":"22"}]}}}`))
	})
	ids, err := fake(t, "tok", "en", mux).DislikedTracks(context.Background(), 7)
	if err != nil || strings.Join(ids, ",") != "12" {
		t.Fatalf("%v %v", ids, err)
	}
}

func likeServer(t *testing.T, got *[]string) *Client {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/users/7/", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Method != "POST" || r.Header.Get("Authorization") != "OAuth tok" {
			t.Errorf("%s %v", r.Method, r.Header)
		}
		*got = append(*got, strings.TrimPrefix(r.URL.Path, "/api.music.yandex.net")+" "+r.Form.Get("track-ids"))
		w.Write([]byte(`{"result":{"revision":4}}`))
	})
	return fake(t, "tok", "en", mux)
}

func TestSetLike(t *testing.T) {
	var got []string
	c := likeServer(t, &got)
	tr := Track{ID: "10", AlbumID: "20"}
	if err := c.SetLike(context.Background(), 7, tr, true); err != nil {
		t.Fatal(err)
	}
	if err := c.SetLike(context.Background(), 7, tr, false); err != nil {
		t.Fatal(err)
	}
	want := "/users/7/likes/tracks/add-multiple 10:20,/users/7/likes/tracks/remove 10:20"
	if strings.Join(got, ",") != want {
		t.Fatalf("%v", got)
	}
}

func TestDislike(t *testing.T) {
	var got []string
	c := likeServer(t, &got)
	if err := c.Dislike(context.Background(), 7, Track{ID: "10", AlbumID: "20"}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "/users/7/dislikes/tracks/add-multiple 10:20" {
		t.Fatalf("%v", got)
	}
}
