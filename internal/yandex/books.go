package yandex

import (
	"context"
	"errors"
	"net/url"
	"strconv"
)

// ErrNotBook is returned when an album asked for as a book is not an audiobook.
var ErrNotBook = errors.New("yandex: not an audiobook")

// Book is an audiobook: its chapters in listening order, which Yandex keeps as an album's songs.
type Book struct {
	ID, Title, CoverURI string
	Narrators           []string
	Chapters            []Track
}

// Book is the audiobook with this album id. The chapters run on across Yandex's volumes, each
// numbered by its place in the whole book from 1. It fails with ErrNotBook for any other album.
func (c *Client) Book(ctx context.Context, id string) (Book, error) {
	var r struct {
		Type     string `json:"type"`
		Title    string `json:"title"`
		CoverURI string `json:"coverUri"`
		Artists  []struct {
			Name string `json:"name"`
		} `json:"artists"`
		Volumes [][]trackJSON `json:"volumes"`
	}
	if err := c.get(ctx, "/albums/"+url.PathEscape(id)+"/with-tracks", &r); err != nil {
		return Book{}, err
	}
	if r.Type != "audiobook" {
		return Book{}, ErrNotBook
	}
	b := Book{ID: id, Title: r.Title, CoverURI: r.CoverURI}
	for _, a := range r.Artists {
		b.Narrators = append(b.Narrators, a.Name)
	}
	for _, v := range r.Volumes {
		for _, ch := range tracksOf(v) {
			ch.Number = len(b.Chapters) + 1
			ch.Album, ch.AlbumID, ch.Disc, ch.Year = r.Title, id, 0, 0
			b.Chapters = append(b.Chapters, ch)
		}
	}
	return b, nil
}

// LikedBooks is the audiobooks the user has liked; liked podcasts are left out.
func (c *Client) LikedBooks(ctx context.Context, uid int64) ([]Album, error) {
	as, err := c.LikedAlbums(ctx, uid)
	if err != nil {
		return nil, err
	}
	var out []Album
	for _, a := range as {
		if a.Audiobook {
			out = append(out, a)
		}
	}
	return out, nil
}

// SearchBooks is one page (from 0, 10 a page) of the audiobooks matching text, and how many
// results there are in all. Yandex searches books and podcasts together, so the total counts
// podcasts too, which are left out of the page.
func (c *Client) SearchBooks(ctx context.Context, text string, page int) (books []Album, total int, err error) {
	var r struct {
		Podcasts struct {
			Total   int         `json:"total"`
			Results []albumJSON `json:"results"`
		} `json:"podcasts"`
	}
	q := url.Values{"text": {text}, "type": {"podcast"}, "page": {strconv.Itoa(page)}, "nocorrect": {"false"}}
	if err := c.get(ctx, "/search?"+q.Encode(), &r); err != nil {
		return nil, 0, err
	}
	for _, a := range r.Podcasts.Results {
		if a := a.album(); a.Audiobook {
			books = append(books, a)
		}
	}
	return books, r.Podcasts.Total, nil
}
