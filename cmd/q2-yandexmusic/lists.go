package main

import (
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// Lists the Q2's pages show (liked songs, a playlist, an album, the chart, search results) are
// fetched whole and kept a short while, as q2-deezer keeps its (cmd/q2-deezer/device.go): pages of
// one list, More…, and the press that plays a song then come from one fetch.

// Timings and limits, which tests change.
var (
	keepFor  = 2 * time.Minute // a list is shown as kept for this long, then fetched again
	answerIn = 8 * time.Second // a request waits this long for a list (Q2 Pod waits 15 s)
	// replyBudget is how long one request from the page has to answer in, whatever it does on the
	// way (a list, sometimes two, then its rows' covers): inside Q2 Pod's 15 s, with room to send.
	replyBudget = 13 * time.Second
	fetchSlots  = 2 // fetches at once: the Q2's memory is small
)

const keepLists = 32 // lists kept at most

// errLoading is a list still being fetched after answerIn.
var errLoading = errors.New("still loading")

// listing is a page's rows; for a list of songs, the songs the rows play; the Yandex address of
// each row's cover, in step with rows ("" for a row without one; nil for a page without covers);
// and for a playlist, its title as Yandex has it. A list of books and a book's page keep what
// Yandex gave instead of rows (books, book), as their rows show what is on the card and in the
// queue, which changes between two requests: the rows are made at each request.
type listing struct {
	rows   []q2spot.Row
	tracks []yandex.Track
	covers []string
	title  string
	books  []yandex.Album
	book   yandex.Book
}

type cache struct {
	mu    sync.Mutex
	m     map[string]*entry
	slots chan struct{}
}

// entry is a key's listing (fetched at at; zero before the first), the fetch under way (busy,
// closed as it ends), and the last fetch's failure while there is no listing to show.
type entry struct {
	l    listing
	at   time.Time
	err  error
	busy chan struct{}
}

func newCache() *cache { return &cache{m: map[string]*entry{}, slots: make(chan struct{}, fetchSlots)} }

// clear forgets every list, as after signing out.
func (c *cache) clear() {
	c.mu.Lock()
	c.m = map[string]*entry{}
	c.mu.Unlock()
}

// get is key's listing: a kept one younger than keepFor; else fetch's, waited for at most answerIn
// (errLoading after, the fetch carrying on); else, while fetch runs again, the one kept.
func (c *cache) get(key string, fetch func() (listing, error)) (listing, error) {
	return c.getBy(key, time.Time{}, fetch)
}

// getBy is get for a request that has to answer by a set time (none when by is zero): it waits for
// the list until then at most, and never longer than answerIn.
func (c *cache) getBy(key string, by time.Time, fetch func() (listing, error)) (listing, error) {
	c.mu.Lock()
	e := c.m[key]
	if e == nil {
		if len(c.m) >= keepLists {
			for k, old := range c.m {
				if old.busy == nil {
					delete(c.m, k)
				}
			}
		}
		e = &entry{}
		c.m[key] = e
	}
	if !e.at.IsZero() && time.Since(e.at) < keepFor {
		defer c.mu.Unlock()
		return e.l, nil
	}
	if e.busy == nil {
		if err := e.err; err != nil { // it failed after its request stopped waiting: say so once, then try again
			delete(c.m, key)
			c.mu.Unlock()
			return listing{}, err
		}
		e.busy = make(chan struct{})
		go c.run(e, fetch)
	}
	busy, kept, l := e.busy, !e.at.IsZero(), e.l
	c.mu.Unlock()
	if kept {
		return l, nil
	}
	wait := answerIn
	if !by.IsZero() {
		wait = min(wait, max(time.Until(by), 0))
	}
	select {
	case <-busy:
	case <-time.After(wait):
		return listing{}, errLoading
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e.at.IsZero() {
		if c.m[key] == e {
			delete(c.m, key) // told: the next request tries again
		}
		return listing{}, e.err
	}
	return e.l, nil
}

// run is e's fetch, once a slot is free; a failure keeps a listing e already has.
func (c *cache) run(e *entry, fetch func() (listing, error)) {
	c.slots <- struct{}{}
	l, err := fetch()
	<-c.slots
	c.mu.Lock()
	if err == nil {
		e.l, e.at, e.err = l, time.Now(), nil
	} else if e.at.IsZero() {
		e.err = err
	}
	close(e.busy)
	e.busy = nil
	c.mu.Unlock()
}

// page is rows from cursor on, as many as one reply holds, with the cursor for the rest and the
// message "pages", which has Q2 Pod (1.5.9 and later) fetch the rest of the list itself.
func page(rows []q2spot.Row, cursor string) q2spot.Reply {
	from, _ := strconv.Atoi(cursor)
	if from < 0 || from > len(rows) {
		from = len(rows)
	}
	r := q2spot.Reply{Rows: rows[from:]}
	if _, kept := r.Encode("0"); from+kept < len(rows) {
		r.Rows = rows[from : from+kept]
		r.Cursor = strconv.Itoa(from + kept)
		r.Message = "pages"
	}
	return r
}

// coveredPage is page for li's rows, each with its cover in place for Q2 Pod when Q2 Pod shows covers.
// Only the reply's rows get theirs, so a long list paged by Q2 Pod fetches its covers page by page.
func (d *daemon) coveredPage(li listing, cursor string, by time.Time) q2spot.Reply {
	r := page(li.rows, cursor)
	if li.covers == nil || len(r.Rows) == 0 || !hasCap("art") {
		return r
	}
	from, _ := strconv.Atoi(cursor)
	if from < 0 || from+len(r.Rows) > len(li.covers) {
		return r
	}
	wait := artWait // the covers come last, in what is left of the reply's time
	if !by.IsZero() {
		wait = min(wait, max(time.Until(by), 0))
	}
	d.covers.ensure(d.ctx, d.client(d.readToken()), r.Rows, li.covers[from:from+len(r.Rows)], wait)
	return r
}

// listFail is a page's answer when its list can't be shown: still loading (asked again every 2 s),
// Yandex unreachable, the sign-in refused, or another refusal.
func listFail(l lang, err error) q2spot.Reply {
	if errors.Is(err, errLoading) {
		return q2spot.Reply{Message: "refresh", Rows: []q2spot.Row{{Kind: "info", Title: l.t("loading")}}}
	}
	return yandexFail(l, err)
}
