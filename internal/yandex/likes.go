package yandex

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
)

// libraryIDs reads a liked or disliked songs list: ids only, the whole list at once.
func (c *Client) libraryIDs(ctx context.Context, path string) ([]string, error) {
	var r struct {
		Library struct {
			Tracks []struct {
				ID flexID `json:"id"`
			} `json:"tracks"`
		} `json:"library"`
	}
	if err := c.get(ctx, path, &r); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(r.Library.Tracks))
	for _, t := range r.Library.Tracks {
		ids = append(ids, string(t.ID))
	}
	return ids, nil
}

// LikedTracks is the ids of the songs the user has liked.
func (c *Client) LikedTracks(ctx context.Context, uid int64) ([]string, error) {
	return c.libraryIDs(ctx, "/users/"+strconv.FormatInt(uid, 10)+"/likes/tracks?if-modified-since-revision=0")
}

// DislikedTracks is the ids of the songs the user has disliked. The SDK spells this list's
// parameter with underscores, unlike the liked songs'.
func (c *Client) DislikedTracks(ctx context.Context, uid int64) ([]string, error) {
	return c.libraryIDs(ctx, "/users/"+strconv.FormatInt(uid, 10)+"/dislikes/tracks?if_modified_since_revision=0")
}

// SetLike likes t, or removes the like.
func (c *Client) SetLike(ctx context.Context, uid int64, t Track, liked bool) error {
	action := "remove"
	if liked {
		action = "add-multiple"
	}
	return c.libraryChange(ctx, uid, "likes", action, t)
}

// Dislike dislikes t: My Wave won't play it again.
func (c *Client) Dislike(ctx context.Context, uid int64, t Track) error {
	return c.libraryChange(ctx, uid, "dislikes", "add-multiple", t)
}

func (c *Client) libraryChange(ctx context.Context, uid int64, list, action string, t Track) error {
	path := fmt.Sprintf("/users/%d/%s/tracks/%s", uid, list, action)
	_, err := c.postForm(ctx, APIBase+path, url.Values{"track-ids": {t.Key()}})
	return err
}
