package yandex

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// hostRewriter sends every request to a local test server, with the host it was meant for as the
// first part of the path, so one mux can stand in for oauth.yandex.ru and api.music.yandex.net.
type hostRewriter struct{ srv *httptest.Server }

func (h hostRewriter) RoundTrip(r *http.Request) (*http.Response, error) {
	u, _ := url.Parse(h.srv.URL)
	r2 := r.Clone(r.Context())
	r2.URL.Scheme, r2.URL.Host = u.Scheme, u.Host
	r2.URL.Path = "/" + r.URL.Host + r.URL.Path
	r2.Host = u.Host
	return http.DefaultTransport.RoundTrip(r2)
}

// fake starts a test server with mux and returns a client whose requests reach it.
func fake(t *testing.T, token, lang string, mux *http.ServeMux) *Client {
	t.Helper()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return New(token, lang, hostRewriter{srv})
}
