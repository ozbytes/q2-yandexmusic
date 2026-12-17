package main

import (
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

func rowsN(n int) []q2spot.Row {
	rows := make([]q2spot.Row, n)
	for i := range rows {
		rows[i] = q2spot.Row{Kind: "info", Title: fmt.Sprintf("Row %d", i)}
	}
	return rows
}

func fastCache(t *testing.T) {
	answerIn, keepFor = 100*time.Millisecond, 2*time.Minute
	t.Cleanup(func() { answerIn, keepFor = 8*time.Second, 2*time.Minute })
}

// A list still loading answers Loading… with refresh; once fetched it is there, from one fetch.
func TestListLoading(t *testing.T) {
	fastCache(t)
	c := newCache()
	gate := make(chan struct{})
	var fetches atomic.Int32
	fetch := func() (listing, error) { fetches.Add(1); <-gate; return listing{rows: rowsN(3)}, nil }
	_, err := c.get("k", fetch)
	if r := listFail(langEN, err); !errors.Is(err, errLoading) || r.Message != "refresh" || r.Rows[0].Title != "Loading…" {
		t.Fatalf("%v %+v", err, r)
	}
	close(gate)
	waitFor(t, "the list", func() bool { l, err := c.get("k", fetch); return err == nil && len(l.rows) == 3 })
	if fetches.Load() != 1 {
		t.Fatalf("%d fetches", fetches.Load())
	}
}

func TestListPaging(t *testing.T) {
	rows := rowsN(150)
	r := page(rows, "")
	if len(r.Rows) != 50 || r.Cursor != "50" || r.Message != "pages" {
		t.Fatalf("first page: %d rows, cursor %q, message %q", len(r.Rows), r.Cursor, r.Message)
	}
	r = page(rows, "100")
	if len(r.Rows) != 50 || r.Cursor != "" || r.Rows[0].Title != "Row 100" {
		t.Fatalf("last page: %d rows, cursor %q", len(r.Rows), r.Cursor)
	}
}

// Yandex unreachable: the page says so and the failure isn't kept; the next request fetches again.
func TestListOffline(t *testing.T) {
	fastCache(t)
	c := newCache()
	fail := true
	fetch := func() (listing, error) {
		if fail {
			return listing{}, fmt.Errorf("%w: test", yandex.ErrNoNetwork)
		}
		return listing{rows: rowsN(1)}, nil
	}
	_, err := c.get("k", fetch)
	if r := listFail(langEN, err); r.Status != q2spot.Offline {
		t.Fatalf("%+v", r)
	}
	fail = false
	if l, err := c.get("k", fetch); err != nil || len(l.rows) != 1 {
		t.Fatalf("%v %v", l, err)
	}
}

// Within keepFor a list is served as kept; after it, fetched again while the kept one shows.
func TestListKeptAndRefreshed(t *testing.T) {
	fastCache(t)
	c := newCache()
	var fetches atomic.Int32
	fetch := func() (listing, error) { n := fetches.Add(1); return listing{rows: rowsN(int(n))}, nil }
	c.get("k", fetch)
	if l, _ := c.get("k", fetch); len(l.rows) != 1 || fetches.Load() != 1 {
		t.Fatalf("refetched within keepFor: %d", fetches.Load())
	}
	keepFor = 0
	if l, _ := c.get("k", fetch); len(l.rows) != 1 {
		t.Fatalf("the kept list wasn't shown while fetching again: %d rows", len(l.rows))
	}
	waitFor(t, "the fresh list", func() bool { return fetches.Load() == 2 })
}

var _ net.Error // listFail classifies network errors through yandex.IsNoNetwork
