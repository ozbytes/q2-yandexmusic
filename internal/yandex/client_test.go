package yandex

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRequestCode(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth.yandex.ru/device/code", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Method != "POST" || r.Form.Get("client_id") != ClientID || r.Form.Get("device_id") != "dev1234567" ||
			r.Form.Get("device_name") != "Q2" {
			t.Errorf("request %s %v", r.Method, r.Form)
		}
		w.Write([]byte(`{"device_code":"dc","user_code":"vi3bukqm","verification_url":"https://ya.ru/device","expires_in":300,"interval":5}`))
	})
	c := fake(t, "", "en", mux)
	code, err := c.RequestCode(context.Background(), "dev1234567", "Q2")
	if err != nil {
		t.Fatal(err)
	}
	want := DeviceCode{DeviceCode: "dc", UserCode: "vi3bukqm", VerificationURL: "https://ya.ru/device",
		ExpiresIn: 300 * time.Second, Interval: 5 * time.Second}
	if code != want {
		t.Fatalf("got %+v", code)
	}
}

func pollWith(t *testing.T, status int, body string) (string, error) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth.yandex.ru/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("grant_type") != "device_code" || r.Form.Get("code") != "dc" ||
			r.Form.Get("client_id") != ClientID || r.Form.Get("client_secret") != ClientSecret {
			t.Errorf("form %v", r.Form)
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	})
	return fake(t, "", "en", mux).PollToken(context.Background(), DeviceCode{DeviceCode: "dc"})
}

func TestPollPending(t *testing.T) {
	if _, err := pollWith(t, 400, `{"error":"authorization_pending"}`); !errors.Is(err, ErrPending) {
		t.Fatalf("err %v", err)
	}
}

func TestPollExpired(t *testing.T) {
	if _, err := pollWith(t, 400, `{"error":"invalid_grant","error_description":"Code has expired"}`); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("invalid_grant: %v", err)
	}
	if _, err := pollWith(t, 400, `{"error":"expired_token"}`); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("expired_token: %v", err)
	}
}

func TestPollToken(t *testing.T) {
	tok, err := pollWith(t, 200, `{"access_token":"tok","refresh_token":"r","token_type":"bearer","expires_in":31536000}`)
	if err != nil || tok != "tok" {
		t.Fatalf("tok %q err %v", tok, err)
	}
}

func TestAccount(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/account/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "OAuth tok" || r.Header.Get("X-Yandex-Music-Client") != MusicClient ||
			r.Header.Get("Accept-Language") != "ru" {
			t.Errorf("headers %v", r.Header)
		}
		w.Write([]byte(`{"invocationInfo":{},"result":{"account":{"uid":42,"login":"ivan@example.com","displayName":"ivan@example.com","fullName":"Иван Петров","serviceAvailable":true},"plus":{"hasPlus":true}}}`))
	})
	a, err := fake(t, "tok", "ru", mux).Account(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := Account{UID: 42, Login: "ivan@example.com", Name: "Иван Петров", HasPlus: true, ServiceAvailable: true}
	if a != want {
		t.Fatalf("got %+v", a)
	}
}

func TestAccountNameFallback(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/account/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"result":{"account":{"uid":42,"login":"ivan","displayName":"Ivan"},"plus":{}}}`))
	})
	a, err := fake(t, "tok", "en", mux).Account(context.Background())
	if err != nil || a.Name != "Ivan" || a.HasPlus || a.ServiceAvailable {
		t.Fatalf("got %+v err %v", a, err)
	}
}

func TestAccountUnauthorized(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/account/status", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"error":"session-expired"}`))
	})
	if _, err := fake(t, "tok", "en", mux).Account(context.Background()); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("401: %v", err)
	}
	mux2 := http.NewServeMux()
	mux2.HandleFunc("/api.music.yandex.net/account/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"result":{"account":{"now":"2026-11-20"},"plus":{}}}`))
	})
	if _, err := fake(t, "tok", "en", mux2).Account(context.Background()); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("no uid: %v", err)
	}
}

func TestRegion(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/account/status", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(451)
	})
	if _, err := fake(t, "tok", "en", mux).Account(context.Background()); !errors.Is(err, ErrRegion) {
		t.Fatalf("err %v", err)
	}
}

type failing struct{}

func (failing) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
}

func TestNoNetwork(t *testing.T) {
	_, err := New("tok", "en", failing{}).Account(context.Background())
	if !IsNoNetwork(err) || errors.Is(err, ErrUnauthorized) {
		t.Fatalf("err %v", err)
	}
	_, err = New("", "en", failing{}).RequestCode(context.Background(), "d", "Q2")
	if !IsNoNetwork(err) {
		t.Fatalf("code: %v", err)
	}
}

func TestErrorHasNoToken(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/account/status", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		w.Write([]byte(`{"error":"oops","errorDescription":"server broke"}`))
	})
	_, err := fake(t, "secret-token-123", "en", mux).Account(context.Background())
	if err == nil || strings.Contains(err.Error(), "secret-token-123") || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err %v", err)
	}
}

// A reply without an expiry gets Yandex's usual five minutes, so a sign-in loop never asks for codes
// back to back.
func TestRequestCodeDefaults(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth.yandex.ru/device/code", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"device_code":"dc","user_code":"u","verification_url":"https://ya.ru/device"}`))
	})
	code, err := fake(t, "", "en", mux).RequestCode(context.Background(), "d", "Q2")
	if err != nil || code.ExpiresIn != 300*time.Second || code.Interval != 5*time.Second {
		t.Fatalf("got %+v err %v", code, err)
	}
}
