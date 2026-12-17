package yandex

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
)

// LyricsMax is the most of a song's lyrics kept: Q2 Pod reads no more of a LYRICS tag than this.
const LyricsMax = 64 << 10

// lyricsKey signs lyrics requests, as Yandex's Android app does (the Python SDK's DEFAULT_SIGN_KEY).
const lyricsKey = "p93jhgh689SBReK6ghtw62"

// lyricsSign signs a lyrics request: HMAC-SHA256 of the track id and the time run together, in
// base64.
func lyricsSign(trackID, ts string) string {
	m := hmac.New(sha256.New, []byte(lyricsKey))
	m.Write([]byte(trackID + ts))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// Lyrics is the song's lyrics: timed ones ("[mm:ss.xx] line", a line each) when Yandex has them,
// else the plain text, and "" without asking when the track says it has none. The text is made
// ready for Q2 Pod: no byte order mark, plain line ends, no blank space at either end, and cut at a
// line's end to at most LyricsMax bytes.
func (c *Client) Lyrics(ctx context.Context, t Track) (string, error) {
	format := "LRC"
	switch {
	case t.SyncLyrics:
	case t.TextLyrics:
		format = "TEXT"
	default:
		return "", nil
	}
	ts := strconv.FormatInt(clock().Unix(), 10)
	q := url.Values{"format": {format}, "timeStamp": {ts}, "sign": {lyricsSign(t.ID, ts)}}
	var r struct {
		DownloadURL string `json:"downloadUrl"`
	}
	if err := c.get(ctx, "/tracks/"+url.PathEscape(t.ID)+"/lyrics?"+q.Encode(), &r); err != nil {
		return "", err
	}
	var b bytes.Buffer
	w := &capWriter{b: &b, max: LyricsMax + 1}
	if _, err := c.Download(ctx, r.DownloadURL, w); err != nil {
		return "", err
	}
	return cleanLyrics(b.Bytes(), w.cut), nil
}

// cleanLyrics readies lyrics for Q2 Pod, which takes a line's timing only from its very start.
// cut says the download was cut short, so its last line is partial even when dropping a byte
// order mark and Windows line ends has brought the text back under LyricsMax.
func cleanLyrics(b []byte, cut bool) string {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	if cut || len(s) > LyricsMax {
		s = s[:min(len(s), LyricsMax)]
		if i := strings.LastIndexByte(s, '\n'); i >= 0 {
			s = s[:i]
		} else {
			s = strings.ToValidUTF8(s, "")
		}
	}
	return strings.TrimSpace(s)
}

// capWriter keeps the first max bytes written to it and quietly drops the rest, so a lyrics file
// far bigger than Q2 Pod reads costs no more memory than that.
type capWriter struct {
	b   *bytes.Buffer
	max int
	cut bool // some bytes were dropped
}

func (w *capWriter) Write(p []byte) (int, error) {
	room := max(w.max-w.b.Len(), 0)
	w.b.Write(p[:min(len(p), room)])
	if len(p) > room {
		w.cut = true
	}
	return len(p), nil
}
