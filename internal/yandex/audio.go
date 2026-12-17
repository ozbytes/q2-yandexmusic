package yandex

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/tlsroots"
)

// clock is the time get-file-info is signed with: tlsroots' corrected time, right on a Q2 whose
// clock was never set. Tests fix it.
var clock = tlsroots.Now

// Audio is where a song's file is and what it is: "flac-mp4" (FLAC in an MP4, Yandex's lossless),
// "flac" or "mp3".
type Audio struct {
	URL, Codec string
}

// fileInfoSign signs a get-file-info request as Yandex's desktop app does: HMAC-SHA256 of the
// parameters run together, in base64 without its last character.
func fileInfoSign(ts, trackID, quality string, codecs []string, transport string) string {
	m := hmac.New(sha256.New, []byte(FileInfoKey))
	m.Write([]byte(ts + trackID + quality + strings.Join(codecs, "") + transport))
	s := base64.StdEncoding.EncodeToString(m.Sum(nil))
	return s[:len(s)-1]
}

// mp3Sign is the older MP3 link's signature: MD5 of a salt, the path without its first "/", and s.
func mp3Sign(path, s string) string {
	sum := md5.Sum([]byte(MP3Salt + strings.TrimPrefix(path, "/") + s))
	return hex.EncodeToString(sum[:])
}

// AudioURL is where to fetch t at quality ("lossless", "hq" or "nq"). It asks get-file-info for
// an unencrypted FLAC or MP3; if Yandex refuses that request for any reason but the network or the
// region, it falls back to the older MP3 link. A refusal as unauthorized falls back too, as it may
// be the signature Yandex refuses: the older link then says whether the sign-in itself is good.
func (c *Client) AudioURL(ctx context.Context, t Track, quality string) (Audio, error) {
	a, err := c.fileInfo(ctx, t, quality)
	if err == nil || IsNoNetwork(err) || errors.Is(err, ErrRegion) || ctx.Err() != nil {
		return a, err
	}
	return c.legacyMP3(ctx, t)
}

func (c *Client) fileInfo(ctx context.Context, t Track, quality string) (Audio, error) {
	codecs := []string{"mp3"}
	if quality == "lossless" {
		// Yandex sends lossless only as FLAC in MP4; asked for plain flac it answers with MP3.
		codecs = []string{"flac-mp4", "flac", "mp3"}
	}
	ts := strconv.FormatInt(clock().Unix(), 10)
	q := url.Values{"ts": {ts}, "trackId": {t.Key()}, "quality": {quality}, "codecs": {strings.Join(codecs, ",")},
		"transports": {"raw"}, "sign": {fileInfoSign(ts, t.Key(), quality, codecs, "raw")}}
	req, err := http.NewRequestWithContext(ctx, "GET", APIBase+"/get-file-info?"+q.Encode(), nil)
	if err != nil {
		return Audio{}, err
	}
	req.Header.Set("X-Yandex-Music-Client", DesktopClient) // the signature is checked against it
	body, err := c.do(req)
	if err != nil {
		return Audio{}, err
	}
	var r struct {
		Result struct {
			DownloadInfo struct {
				URL   string `json:"url"`
				Codec string `json:"codec"`
			} `json:"downloadInfo"`
		} `json:"result"`
	}
	if json.Unmarshal(body, &r) != nil || r.Result.DownloadInfo.URL == "" {
		return Audio{}, fmt.Errorf("yandex: get-file-info: no link")
	}
	d := r.Result.DownloadInfo
	codec := "mp3"
	switch d.Codec {
	case "flac-mp4", "flac":
		codec = d.Codec
	}
	return Audio{URL: d.URL, Codec: codec}, nil
}

// legacyMP3 is the best full MP3 from the older download-info, whose link is fetched as XML and
// signed with mp3Sign.
func (c *Client) legacyMP3(ctx context.Context, t Track) (Audio, error) {
	var infos []struct {
		Codec           string `json:"codec"`
		Bitrate         int    `json:"bitrateInKbps"`
		Preview         bool   `json:"preview"`
		DownloadInfoURL string `json:"downloadInfoUrl"`
	}
	if err := c.get(ctx, "/tracks/"+t.ID+"/download-info", &infos); err != nil {
		return Audio{}, err
	}
	best, rate := "", 0
	for _, i := range infos {
		if i.Codec == "mp3" && !i.Preview && i.Bitrate > rate {
			best, rate = i.DownloadInfoURL, i.Bitrate
		}
	}
	if best == "" {
		return Audio{}, fmt.Errorf("yandex: download-info: no full MP3")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", best, nil)
	if err != nil {
		return Audio{}, err
	}
	body, err := c.do(req) // not the API's host, so no token is sent
	if err != nil {
		return Audio{}, err
	}
	var x struct {
		Host string `xml:"host"`
		Path string `xml:"path"`
		TS   string `xml:"ts"`
		S    string `xml:"s"`
	}
	if xml.Unmarshal(body, &x) != nil || x.Host == "" || x.Path == "" {
		return Audio{}, fmt.Errorf("yandex: download-info: unreadable link")
	}
	return Audio{URL: "https://" + x.Host + "/get-mp3/" + mp3Sign(x.Path, x.S) + "/" + x.TS + x.Path, Codec: "mp3"}, nil
}

// stallTimeout is how long a download may receive nothing before it counts as a dropped connection.
var stallTimeout = 30 * time.Second

// Download copies the file at u to w, never holding it whole, and returns its length. No token is
// sent. A connection that drops or stalls part way is ErrNoNetwork, so the caller can try again.
func (c *Client) Download(ctx context.Context, u string, w io.Writer) (int64, error) {
	return c.DownloadSized(ctx, u, w, nil)
}

// DownloadSized is Download that first tells size the file's length, from the reply's headers and
// before any byte is written (-1 when Yandex doesn't say), so a progress bar can start at once.
func (c *Client) DownloadSized(ctx context.Context, u string, w io.Writer, size func(total int64)) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", UserAgent)
	resp, err := c.dl.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			return 0, fmt.Errorf("%w: download", ErrNoNetwork)
		}
		return 0, ctx.Err()
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, &StatusError{Status: resp.StatusCode, Path: "download"}
	}
	if size != nil {
		size(resp.ContentLength)
	}
	// A timer that cancels the request when no bytes arrive for stallTimeout.
	stall := time.AfterFunc(stallTimeout, cancel)
	defer stall.Stop()
	n, err := io.Copy(w, readFunc(func(p []byte) (int, error) {
		k, err := resp.Body.Read(p)
		if k > 0 {
			stall.Reset(stallTimeout)
		}
		return k, err
	}))
	if err == nil && resp.ContentLength >= 0 && n != resp.ContentLength {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		var we WriteError
		if errors.As(err, &we) {
			return n, err // the card, not the network: still a WriteError for the caller
		}
		return n, fmt.Errorf("%w: download cut short after %d bytes", ErrNoNetwork, n)
	}
	return n, nil
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

// WriteError marks an error from Download's destination, so a full or missing card isn't reported
// as a network failure. Writers that want that distinction return their errors wrapped in it.
type WriteError struct{ Err error }

func (e WriteError) Error() string { return e.Err.Error() }
