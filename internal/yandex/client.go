package yandex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/tlsroots"
)

var (
	// ErrUnauthorized is Yandex refusing the token: it expired, was revoked, or is wrong.
	ErrUnauthorized = errors.New("yandex: the sign-in is no longer valid")
	// ErrNoNetwork is Yandex being unreachable: no Wi-Fi, no DNS, a refused or dropped connection.
	ErrNoNetwork = errors.New("yandex: can't reach Yandex")
	// ErrRegion is Yandex refusing the request because of where it comes from (HTTP 451).
	ErrRegion = errors.New("yandex: not available in this region")
)

// IsNoNetwork reports whether err means Yandex couldn't be reached, as opposed to Yandex answering
// with a refusal. A dropped connection must never be taken for an expired sign-in.
func IsNoNetwork(err error) bool { return errors.Is(err, ErrNoNetwork) }

// Client talks to Yandex Music for one signed-in account (or none, for signing in).
type Client struct {
	token string
	lang  string       // "en" or "ru": the Accept-Language Yandex answers in
	http  *http.Client // API calls, each limited to 15 s
	dl    *http.Client // song downloads, which take longer: limited by Download's stall timer
}

// New is a client using token (empty to sign in) and lang. rt carries every request; nil is the
// app's own TLS roots, as the Q2 has none.
func New(token, lang string, rt http.RoundTripper) *Client {
	if rt == nil {
		rt = tlsroots.Client(0).Transport
	}
	return &Client{token: token, lang: lang, http: &http.Client{Transport: rt, Timeout: 15 * time.Second},
		dl: &http.Client{Transport: rt}}
}

// apiError is how Yandex describes a refusal, at the top level or inside "result".
type apiError struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"errorDescription"`
	Description      string `json:"error_description"`
}

// do sends req and returns the body of a 2xx reply. Other replies become errors that name the
// status and Yandex's reason, never the token.
func (c *Client) do(req *http.Request) ([]byte, error) {
	req.Header.Set("User-Agent", UserAgent)
	if req.Header.Get("X-Yandex-Music-Client") == "" {
		req.Header.Set("X-Yandex-Music-Client", MusicClient)
	}
	req.Header.Set("Accept-Language", c.lang)
	if c.token != "" && strings.HasPrefix(req.URL.String(), APIBase) {
		req.Header.Set("Authorization", "OAuth "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("%w: %s %s", ErrNoNetwork, req.Method, req.URL.Path)
		}
		return nil, fmt.Errorf("yandex: %s %s: %w", req.Method, req.URL.Path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: reading %s", ErrNoNetwork, req.URL.Path)
	}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return body, nil
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return body, ErrUnauthorized
	case resp.StatusCode == 451:
		return body, ErrRegion
	}
	return body, &StatusError{Status: resp.StatusCode, Path: req.URL.Path, Reason: reason(body)}
}

// StatusError is a refusal other than the ones with their own error: the HTTP status and Yandex's
// reason, which callers like PollToken read.
type StatusError struct {
	Status       int
	Path, Reason string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("yandex: %s: HTTP %d %s", e.Path, e.Status, e.Reason)
}

// reason is Yandex's error code and description from a reply body, "" without one.
func reason(body []byte) string {
	var top struct {
		apiError
		Result apiError `json:"result"`
	}
	if json.Unmarshal(body, &top) != nil {
		return ""
	}
	e := top.apiError
	if e.Error == "" {
		e = top.Result
	}
	desc := e.ErrorDescription
	if desc == "" {
		desc = e.Description
	}
	return strings.TrimSpace(e.Error + " " + desc)
}

// get fetches path from the API and decodes its "result" into out.
func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", APIBase+path, nil)
	if err != nil {
		return err
	}
	body, err := c.do(req)
	if err != nil {
		return err
	}
	var wrap struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		return fmt.Errorf("yandex: %s: unreadable reply", path)
	}
	if err := json.Unmarshal(wrap.Result, out); err != nil {
		return fmt.Errorf("yandex: %s: unreadable result", path)
	}
	return nil
}

// postForm sends form to a full URL and returns the reply body, as the OAuth calls need.
func (c *Client) postForm(ctx context.Context, u string, form url.Values) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", u, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.do(req)
}

// postJSON sends body as JSON to the API at path and decodes the reply's "result" into out.
func (c *Client) postJSON(ctx context.Context, path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", APIBase+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	reply, err := c.do(req)
	if err != nil {
		return err
	}
	var wrap struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(reply, &wrap); err != nil {
		return fmt.Errorf("yandex: %s: unreadable reply", path)
	}
	if err := json.Unmarshal(wrap.Result, out); err != nil {
		return fmt.Errorf("yandex: %s: unreadable result", path)
	}
	return nil
}

// postFormResult sends form to the API at path and decodes the reply's "result" into out.
func (c *Client) postFormResult(ctx context.Context, path string, form url.Values, out any) error {
	body, err := c.postForm(ctx, APIBase+path, form)
	if err != nil {
		return err
	}
	var wrap struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		return fmt.Errorf("yandex: %s: unreadable reply", path)
	}
	if err := json.Unmarshal(wrap.Result, out); err != nil {
		return fmt.Errorf("yandex: %s: unreadable result", path)
	}
	return nil
}
