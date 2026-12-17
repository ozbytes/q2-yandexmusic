package yandex

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestBook(t *testing.T) {
	c := serve(t, map[string]string{"/albums/7/with-tracks": `{"result":{"id":7,"type":"audiobook","metaType":"podcast",` +
		`"title":"Автор. «Книга»","coverUri":"c/%%","artists":[{"name":"Чтец"}],"volumes":[[` +
		`{"id":11,"title":"Автор. «Книга». Часть 1","durationMs":60000,"albums":[{"id":7,"title":"x","year":2020,"trackPosition":{"volume":1,"index":5}}]},` +
		`{"id":12,"title":"Автор. «Книга». Часть 2","durationMs":60000}],[` +
		`{"id":13,"title":"Автор. «Книга». Часть 3","durationMs":60000,"available":false}]]}}`})
	b, err := c.Book(context.Background(), "7")
	if err != nil {
		t.Fatal(err)
	}
	if b.ID != "7" || b.Title != "Автор. «Книга»" || b.CoverURI != "c/%%" || len(b.Narrators) != 1 || b.Narrators[0] != "Чтец" || len(b.Chapters) != 3 {
		t.Fatalf("%+v", b)
	}
	for i, ch := range b.Chapters {
		if ch.Number != i+1 || ch.Album != b.Title || ch.AlbumID != "7" || ch.Disc != 0 || ch.Year != 0 {
			t.Errorf("chapter %d: %+v", i, ch)
		}
	}
	if b.Chapters[2].Available || !b.Chapters[1].Available || b.Chapters[2].ID != "13" || b.Chapters[0].Duration != time.Minute {
		t.Fatalf("chapters %+v", b.Chapters)
	}
}

func TestBookRefusesMusic(t *testing.T) {
	c := serve(t, map[string]string{"/albums/8/with-tracks": `{"result":{"id":8,"metaType":"music","title":"Disc","volumes":[[{"id":1,"title":"S"}]]}}`})
	if _, err := c.Book(context.Background(), "8"); !errors.Is(err, ErrNotBook) {
		t.Fatalf("err %v", err)
	}
}

func TestLikedBooksOnlyAudiobooks(t *testing.T) {
	c := serve(t, map[string]string{"/users/7/likes/albums": `{"result":[` +
		`{"album":{"id":1,"title":"Disc","metaType":"music"}},` +
		`{"album":{"id":2,"title":"Book","type":"audiobook","metaType":"podcast"}},` +
		`{"album":{"id":3,"title":"Cast","type":"podcast","metaType":"podcast"}}]}`})
	ctx := context.Background()
	bs, err := c.LikedBooks(ctx, 7)
	if err != nil || len(bs) != 1 || bs[0].ID != "2" || !bs[0].Audiobook || !bs[0].Book {
		t.Fatalf("%+v %v", bs, err)
	}
	as, err := c.LikedAlbums(ctx, 7)
	if err != nil || len(as) != 3 || as[0].Book || as[0].Audiobook || !as[1].Book || !as[1].Audiobook || !as[2].Book || as[2].Audiobook {
		t.Fatalf("%+v %v", as, err)
	}
}

func TestSearchBooks(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("text") != "мастер" || q.Get("type") != "podcast" || q.Get("page") != "2" || q.Get("nocorrect") != "false" {
			t.Errorf("query %v", q)
		}
		w.Write([]byte(`{"result":{"podcasts":{"total":22,"perPage":10,"results":[` +
			`{"id":1,"title":"Мастер","type":"audiobook","metaType":"podcast"},` +
			`{"id":2,"title":"Cast","type":"podcast","metaType":"podcast"}]}}}`))
	})
	c := fake(t, "tok", "en", mux)
	books, total, err := c.SearchBooks(context.Background(), "мастер", 2)
	if err != nil || total != 22 || len(books) != 1 || books[0].ID != "1" || !books[0].Audiobook {
		t.Fatalf("%+v %d %v", books, total, err)
	}
}
