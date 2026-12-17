package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/mp4flac/mp4flactest"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// fakeYandex stands in for oauth.yandex.ru and api.music.yandex.net. It is the app's transport:
// each request goes to a local test server, with the host it was meant for as the first part of
// the path. Its knobs change what Yandex answers.
type fakeYandex struct {
	srv *httptest.Server

	mu               sync.Mutex
	codes            int  // device codes handed out
	approved         bool // the next poll succeeds
	expireNext       bool // the next poll says the code expired
	offline          bool // every request fails as with no Wi-Fi
	unauthorized     bool // the account call refuses the token
	plus             bool
	serviceAvailable bool
	holdCodes        chan struct{} // while set, device/code waits for it to close
	cdnFails         int           // the next N song downloads fail as with no Wi-Fi
	cdnHold          chan struct{} // while set, song downloads wait for it to close
	cdnRequests      int
	qualities        []string                 // the quality of each get-file-info request
	waveN            int                      // My Wave songs handed out so far
	waveSessions     int                      // My Wave sessions started
	waveSeedsSent    [][]string               // each new session's seeds, in order
	waveQueues       []string                 // the queue of each request for more songs
	feedback         []string                 // My Wave reports, as "type trackId played"
	unknownNext      bool                     // the next request for more songs says the session is unknown
	fileInfoStatus   int                      // when set, get-file-info answers with this HTTP status
	cdnStatus        int                      // when set, song downloads answer with this HTTP status
	coverHold        chan struct{}            // while set, covers wait for it to close
	coverRequests    map[string]int           // cover requests, by path ("/c/1/100x100")
	coverStatus      map[string]int           // a cover path answers with this HTTP status
	coverBody        map[string][]byte        // a cover path answers with these bytes
	distinctCovers   bool                     // each song has a cover of its own, avatars.example/c/<n>/%%
	trackRequests    int                      // requests for songs by id (/tracks)
	accountHold      chan struct{}            // while set, the account call waits for it to close
	trackDelay       time.Duration            // each request for songs by id takes this long
	coverDrops       map[string]int           // a cover path's next N requests drop, as on a Wi-Fi blip
	songHold         map[string]chan struct{} // a song's download waits for its channel to close
	noLyrics         map[string]bool          // songs sent without lyricsInfo, as having no lyrics
	lyricsHold       chan struct{}            // while set, lyrics requests wait for it to close
	lyricsStatus     int                      // when set, lyrics requests answer with this HTTP status
	lyricsRequests   int                      // lyrics requests (/tracks/<id>/lyrics)
	songStatus       map[string]int           // a song's download answers with this HTTP status
	songFails        map[string]int           // a song's next N downloads fail as with no Wi-Fi
	served           map[string]bool          // songs whose download was sent whole
	lossless         bool                     // lossless requests get FLAC in MP4
	midHold          chan struct{}            // while set, an MP4 stops half way until it closes
	liked, disliked  map[string]bool          // the user's liked and disliked songs, by id
	likeCalls        []string                 // like changes, as "list action id:album"
	unavailable      map[string]bool          // songs Yandex marks unavailable
	chartSize        int                      // songs in the chart (100 when 0)
	listFetches      map[string]int           // requests for each list, by path
	listHold         chan struct{}            // while set, list requests wait for it to close
	topSong          int                      // when set, playlists and albums start with this song
	searches         []string                 // each search's text and type, as "text|type"
	playlistSize     int                      // songs in others' playlists (3 when 0)
	mineSize         int                      // songs in the user's own playlist, Mine (2 when 0)
	theirsTitle      string                   // the liked playlist's title ("Theirs" when "")
	foundTitle       string                   // others' playlists' title ("Found" when "", none when "-")
	auths            []string                 // Authorization headers the account call saw
	bookCodec        string                   // when set, get-file-info answers this codec for the book's chapters
	endlessBooks     bool                     // every page of a book search holds the book 900, of 1000 results
}

const fakeToken = "faketok-0123456789"

func newFakeYandex(t *testing.T) *fakeYandex {
	f := &fakeYandex{plus: true, serviceAvailable: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth.yandex.ru/device/code", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		hold := f.holdCodes
		f.mu.Unlock()
		if hold != nil {
			<-hold
		}
		f.mu.Lock()
		f.codes++
		n := f.codes
		f.mu.Unlock()
		fmt.Fprintf(w, `{"device_code":"dc%d","user_code":"code%04d","verification_url":"https://ya.ru/device","expires_in":300,"interval":1}`, n, n)
	})
	mux.HandleFunc("/oauth.yandex.ru/token", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case f.expireNext:
			f.expireNext = false
			w.WriteHeader(400)
			w.Write([]byte(`{"error":"invalid_grant","error_description":"Code has expired"}`))
		case f.approved:
			f.approved = false
			fmt.Fprintf(w, `{"access_token":%q,"expires_in":31536000}`, fakeToken)
		default:
			w.WriteHeader(400)
			w.Write([]byte(`{"error":"authorization_pending"}`))
		}
	})
	mux.HandleFunc("/api.music.yandex.net/account/status", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		hold := f.accountHold
		f.mu.Unlock()
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		if f.unauthorized || r.Header.Get("Authorization") != "OAuth "+fakeToken {
			w.WriteHeader(401)
			return
		}
		fmt.Fprintf(w, `{"result":{"account":{"uid":7,"login":"test@example.com","fullName":"Test User","serviceAvailable":%t},"plus":{"hasPlus":%t}}}`,
			f.serviceAvailable, f.plus)
	})
	batch := func(w http.ResponseWriter, sid string) { // the next three songs, as My Wave sends them
		var seq []string
		for i := 0; i < 3; i++ {
			f.waveN++
			n := f.waveN
			seq = append(seq, fmt.Sprintf(`{"track":{"id":"%d","title":"Song %d","artists":[{"name":"Artist"}],`+
				`"albums":[{"id":100,"title":"Album","year":2024,"trackPosition":{"index":%d}}],`+
				`"coverUri":"avatars.example/c/%%%%","durationMs":180000}}`, n, n, n))
		}
		fmt.Fprintf(w, `{"result":{"radioSessionId":%q,"batchId":"b%d","sequence":[%s]}}`, sid, f.waveN, strings.Join(seq, ","))
	}
	mux.HandleFunc("/api.music.yandex.net/rotor/session/new", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Seeds []string `json:"seeds"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.waveSeedsSent = append(f.waveSeedsSent, body.Seeds)
		f.waveSessions++
		batch(w, fmt.Sprintf("s%d", f.waveSessions))
	})
	mux.HandleFunc("/api.music.yandex.net/rotor/session/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		sid := strings.Split(strings.TrimPrefix(r.URL.Path, "/api.music.yandex.net/rotor/session/"), "/")[0]
		switch {
		case strings.HasSuffix(r.URL.Path, "/tracks"):
			var body struct{ Queue []string }
			json.NewDecoder(r.Body).Decode(&body)
			f.waveQueues = append(f.waveQueues, strings.Join(body.Queue, ","))
			if f.unknownNext {
				f.unknownNext = false
				w.Write([]byte(`{"result":{"unknownSession":true}}`))
				return
			}
			batch(w, sid)
		case strings.HasSuffix(r.URL.Path, "/feedback"):
			var body struct {
				Event struct {
					Type    string   `json:"type"`
					TrackID string   `json:"trackId"`
					Played  *float64 `json:"totalPlayedSeconds"`
				} `json:"event"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			e := body.Event.Type + " " + body.Event.TrackID
			if body.Event.Played != nil {
				e += fmt.Sprintf(" %g", *body.Event.Played)
			}
			f.feedback = append(f.feedback, strings.TrimSpace(e))
			w.Write([]byte(`{"result":"ok"}`))
		}
	})
	mux.HandleFunc("/api.music.yandex.net/tracks/", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api.music.yandex.net/tracks/"), "/lyrics"); ok {
			// A song's lyrics: a link to "[00:01.00] Words of song <id>".
			f.mu.Lock()
			f.lyricsRequests++
			hold, status := f.lyricsHold, f.lyricsStatus
			f.mu.Unlock()
			if hold != nil {
				select {
				case <-hold:
				case <-r.Context().Done():
					return
				}
			}
			if status != 0 {
				w.WriteHeader(status)
				return
			}
			fmt.Fprintf(w, `{"result":{"downloadUrl":"https://lyrics.example/%s"}}`, id)
			return
		}
		// The older MP3 link (download-info): refused as get-file-info is, else not served.
		f.mu.Lock()
		status := f.fileInfoStatus
		f.mu.Unlock()
		if status == 0 {
			status = 404
		}
		w.WriteHeader(status)
	})
	mux.HandleFunc("/api.music.yandex.net/users/7/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.liked == nil {
			f.liked, f.disliked = map[string]bool{}, map[string]bool{}
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api.music.yandex.net/users/7/"), "/")
		switch {
		case parts[0] == "playlists" && len(parts) == 2 && parts[1] == "list":
			w.Write([]byte(`{"result":[{"title":"Mine","kind":3,"trackCount":2,"owner":{"uid":7},"cover":{"uri":"avatars.example/pl/3/%%"}}]}`))
			return
		case parts[0] == "playlists":
			n := f.mineSize
			if n == 0 {
				n = 2
			}
			f.songList(w, r, n, "Mine")
			return
		case parts[0] == "likes" && parts[1] == "playlists":
			title := f.theirsTitle
			if title == "" {
				title = "Theirs"
			}
			fmt.Fprintf(w, `{"result":[{"playlist":{"title":%q,"kind":5,"trackCount":3,"owner":{"uid":9}}}]}`, title)
			return
		case parts[0] == "likes" && parts[1] == "albums":
			// The audiobook 900 and the podcast 950 are liked albums too, as Yandex lists them.
			w.Write([]byte(`{"result":[{"album":{"id":900,"title":"Book","type":"audiobook","metaType":"podcast","trackCount":3,"coverUri":"avatars.example/bk/900/%%","artists":[{"name":"Narrator"}]}},` +
				`{"album":{"id":950,"title":"Podcast","type":"podcast","metaType":"podcast","trackCount":5,"artists":[{"name":"Host"}]}},` +
				`{"album":{"id":100,"title":"Album","year":2024,"trackCount":3,"coverUri":"avatars.example/al/100/%%","artists":[{"name":"Artist"}]}}]}`))
			return
		case parts[0] == "likes" && parts[1] == "artists":
			w.Write([]byte(`{"result":[{"artist":{"id":3,"name":"Artist","cover":{"uri":"avatars.example/ar/3/%%"}}}]}`))
			return
		}
		set := f.liked
		if parts[0] == "dislikes" {
			set = f.disliked
		}
		if len(parts) == 2 { // the list
			var ids []string
			for id := range set {
				ids = append(ids, fmt.Sprintf(`{"id":%q,"albumId":"100"}`, id))
			}
			fmt.Fprintf(w, `{"result":{"library":{"uid":7,"tracks":[%s]}}}`, strings.Join(ids, ","))
			return
		}
		r.ParseForm()
		key := r.Form.Get("track-ids")
		id, _, _ := strings.Cut(key, ":")
		set[id] = parts[2] == "add-multiple"
		if !set[id] {
			delete(set, id)
		}
		f.likeCalls = append(f.likeCalls, parts[0]+" "+parts[2]+" "+key)
		w.Write([]byte(`{"result":{"revision":2}}`))
	})
	mux.HandleFunc("/api.music.yandex.net/users/", func(w http.ResponseWriter, r *http.Request) { // others' playlists
		f.mu.Lock()
		defer f.mu.Unlock()
		n := f.playlistSize
		if n == 0 {
			n = 3
		}
		title := f.foundTitle
		switch {
		case strings.HasPrefix(r.URL.Path, "/api.music.yandex.net/users/9/playlists/5"):
			title = cmp.Or(f.theirsTitle, "Theirs")
		case title == "":
			title = "Found"
		case title == "-":
			title = ""
		}
		f.songList(w, r, n, title)
	})
	mux.HandleFunc("/api.music.yandex.net/tracks", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		delay := f.trackDelay
		f.mu.Unlock()
		time.Sleep(delay)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.trackRequests++
		r.ParseForm()
		var out []string
		for _, id := range strings.Split(r.Form.Get("track-ids"), ",") {
			id, _, _ = strings.Cut(id, ":")
			n, _ := strconv.Atoi(id)
			out = append(out, f.trackJSON(n))
		}
		fmt.Fprintf(w, `{"result":[%s]}`, strings.Join(out, ","))
	})
	mux.HandleFunc("/api.music.yandex.net/albums/900/with-tracks", func(w http.ResponseWriter, r *http.Request) {
		// An audiobook: "Book" read by Narrator, chapters 901 to 903 of a minute each.
		f.mu.Lock()
		var chapters []string
		for n := 1; n <= 3; n++ {
			avail := ""
			if f.unavailable[strconv.Itoa(900+n)] {
				avail = `,"available":false`
			}
			chapters = append(chapters, fmt.Sprintf(`{"id":"%d","title":"Book. Part %d","artists":[{"id":5,"name":"Narrator"}],`+
				`"albums":[{"id":900,"title":"Book","trackPosition":{"index":%d}}],`+
				`"coverUri":"avatars.example/c/%%%%","durationMs":60000%s}`, 900+n, n, n, avail))
		}
		f.mu.Unlock()
		fmt.Fprintf(w, `{"result":{"id":900,"type":"audiobook","title":"Book","coverUri":"avatars.example/c/%%%%",`+
			`"artists":[{"name":"Narrator"}],"volumes":[[%s]]}}`, strings.Join(chapters, ","))
	})
	mux.HandleFunc("/api.music.yandex.net/albums/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.listRequest(r)
		fmt.Fprintf(w, `{"result":{"id":100,"volumes":[[%s]]}}`, strings.Join(f.songs(3), ","))
	})
	mux.HandleFunc("/api.music.yandex.net/artists/3/tracks", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		fmt.Fprintf(w, `{"result":{"tracks":[%s]}}`, strings.Join(f.songs(3), ","))
	})
	mux.HandleFunc("/api.music.yandex.net/artists/3/direct-albums", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"result":{"albums":[{"id":100,"title":"Album","year":2024,"trackCount":3,"artists":[{"name":"Artist"}]}]}}`))
	})
	mux.HandleFunc("/api.music.yandex.net/landing3/chart", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.listRequest(r)
		n := f.chartSize
		if n == 0 {
			n = 100
		}
		var items []string
		for _, t := range f.songs(n) {
			items = append(items, `{"track":`+t+`}`)
		}
		fmt.Fprintf(w, `{"result":{"chart":{"tracks":[%s]}}}`, strings.Join(items, ","))
	})
	mux.HandleFunc("/api.music.yandex.net/landing3", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"result":{"blocks":[{"entities":[{"data":{"type":"recentTracks","data":{"title":"Премьера","kind":21,"trackCount":3,"owner":{"uid":692},"cover":{"type":"mosaic","itemsUri":["avatars.example/pl/21/%%"]}}}}]}]}}`))
	})
	mux.HandleFunc("/api.music.yandex.net/search", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		q := r.URL.Query()
		f.searches = append(f.searches, q.Get("text")+"|"+q.Get("type"))
		if q.Get("type") == "podcast" && f.endlessBooks {
			w.Write([]byte(`{"result":{"podcasts":{"total":1000,"results":[` +
				`{"id":900,"title":"Book","type":"audiobook","metaType":"podcast","trackCount":3,"artists":[{"name":"Narrator"}]}]}}}`))
			return
		}
		if q.Get("type") == "podcast" && q.Get("text") != "nothing" && q.Get("page") == "0" {
			// Books and podcasts are searched together: the book 900 and the podcast 950.
			w.Write([]byte(`{"result":{"podcasts":{"total":2,"results":[` +
				`{"id":900,"title":"Book","type":"audiobook","metaType":"podcast","trackCount":3,"coverUri":"avatars.example/bk/900/%%","artists":[{"name":"Narrator"}]},` +
				`{"id":950,"title":"Podcast","type":"podcast","metaType":"podcast","trackCount":5,"artists":[{"name":"Host"}]}]}}}`))
			return
		}
		if q.Get("text") == "nothing" || q.Get("page") != "0" { // results on the first page only
			w.Write([]byte(`{"result":{"tracks":{"total":0,"results":[]}}}`))
			return
		}
		fmt.Fprintf(w, `{"result":{"best":{"type":"artist","result":{"id":3,"name":"КИНО"}},`+
			`"tracks":{"total":12,"results":[%s]},`+
			`"artists":{"total":1,"results":[{"id":3,"name":"КИНО"}]},`+
			`"albums":{"total":1,"results":[{"id":100,"title":"Album","year":2024,"trackCount":3,"artists":[{"name":"КИНО"}]}]},`+
			`"playlists":{"total":0,"results":[]}}}`, strings.Join(f.songs(3), ","))
	})
	mux.HandleFunc("/api.music.yandex.net/get-file-info", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.qualities = append(f.qualities, r.URL.Query().Get("quality"))
		status := f.fileInfoStatus
		f.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		id, _, _ := strings.Cut(r.URL.Query().Get("trackId"), ":")
		f.mu.Lock()
		lossless := f.lossless && r.URL.Query().Get("quality") == "lossless"
		bookCodec := f.bookCodec
		f.mu.Unlock()
		if n, _ := strconv.Atoi(id); bookCodec != "" && n >= 901 && n <= 903 {
			fmt.Fprintf(w, `{"result":{"downloadInfo":{"url":"https://cdn.example/%s.%s","codec":%q,"bitrate":0}}}`, id, bookCodec, bookCodec)
			return
		}
		if lossless {
			fmt.Fprintf(w, `{"result":{"downloadInfo":{"url":"https://cdn.example/%s.m4a","codec":"flac-mp4","bitrate":0}}}`, id)
			return
		}
		fmt.Fprintf(w, `{"result":{"downloadInfo":{"url":"https://cdn.example/%s.mp3","codec":"mp3","bitrate":320}}}`, id)
	})
	mux.HandleFunc("/cdn.example/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".m4a") { // a lossless song: FLAC frames in an MP4
			data := fakeLossless()
			f.mu.Lock()
			hold := f.midHold
			f.mu.Unlock()
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.Write(data[:len(data)/2])
			w.(http.Flusher).Flush()
			if hold != nil {
				select {
				case <-hold:
				case <-r.Context().Done():
					return
				}
			}
			w.Write(data[len(data)/2:])
			return
		}
		f.mu.Lock()
		f.cdnRequests++
		fail := f.cdnFails > 0
		if fail {
			f.cdnFails--
		}
		if id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/cdn.example/"), ".mp3"); f.songFails[id] > 0 {
			f.songFails[id]--
			fail = true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/cdn.example/"), ".mp3")
		hold, status := f.cdnHold, f.cdnStatus
		if f.songStatus[id] != 0 {
			status = f.songStatus[id]
		}
		if h := f.songHold[id]; h != nil {
			hold = h
		}
		f.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		if fail {
			w.Header().Set("Content-Length", "4000")
			w.Write(make([]byte, 100))
			w.(http.Flusher).Flush()    // sent, so the client can't quietly retry
			panic(http.ErrAbortHandler) // the connection drops part way
		}
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Length", "4000") // as the real server says, so progress knows the size
		w.Write(make([]byte, 4000))
		f.mu.Lock()
		if f.served == nil {
			f.served = map[string]bool{}
		}
		f.served[id] = true
		f.mu.Unlock()
	})
	mux.HandleFunc("/lyrics.example/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "[00:01.00] Words of song %s\n", strings.TrimPrefix(r.URL.Path, "/lyrics.example/"))
	})
	mux.HandleFunc("/avatars.example/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/avatars.example")
		f.mu.Lock()
		hold := f.coverHold
		if f.coverRequests == nil {
			f.coverRequests = map[string]int{}
		}
		f.coverRequests[path]++
		status, body := f.coverStatus[path], f.coverBody[path]
		drop := f.coverDrops[path] > 0
		if drop {
			f.coverDrops[path]--
		}
		f.mu.Unlock()
		if drop {
			w.Header().Set("Content-Length", "4000")
			w.Write(make([]byte, 100))
			w.(http.Flusher).Flush()    // sent, so the client can't quietly retry
			panic(http.ErrAbortHandler) // the connection drops part way
		}
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		if body != nil {
			w.Write(body)
			return
		}
		var b bytes.Buffer
		jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil)
		w.Write(b.Bytes())
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeYandex) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	off := f.offline
	f.mu.Unlock()
	if off {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("network is unreachable")}
	}
	u, _ := url.Parse(f.srv.URL)
	r2 := r.Clone(r.Context())
	r2.URL.Scheme, r2.URL.Host = u.Scheme, u.Host
	r2.URL.Path = "/" + r.URL.Host + r.URL.Path
	r2.Host = u.Host
	return http.DefaultTransport.RoundTrip(r2)
}

// set changes knobs under the fake's lock.
func (f *fakeYandex) set(fn func(f *fakeYandex)) {
	f.mu.Lock()
	fn(f)
	f.mu.Unlock()
}

func (f *fakeYandex) approve() { f.set(func(f *fakeYandex) { f.approved = true }) }

func (f *fakeYandex) codeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.codes
}

// fakeTrack is song n as the fake hands it out: "Song n" by Artist, on album 100, three minutes.
func fakeTrack(n int) yandex.Track {
	return yandex.Track{ID: fmt.Sprint(n), AlbumID: "100", Title: fmt.Sprintf("Song %d", n), Album: "Album",
		Artists: []string{"Artist"}, CoverURI: "avatars.example/c/%%", Duration: 180 * time.Second}
}

// reports are My Wave's reports so far.
func (f *fakeYandex) reports() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.feedback...)
}

func (f *fakeYandex) fileInfoCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.qualities)
}

func (f *fakeYandex) wasServed(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.served[id]
}

// fakeFrames are the FLAC frames of the fake's lossless songs.
var fakeFrames = [][]byte{mp4flactest.Frame(3000, 1), mp4flactest.Frame(2000, 2), mp4flactest.Frame(2500, 3)}

func fakeLossless() []byte {
	return mp4flactest.MP4(mp4flactest.StreamInfo(true), [][][]byte{fakeFrames[:2], fakeFrames[2:]}, 100, false)
}

func (f *fakeYandex) isLiked(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.liked[id]
}

// trackJSON is song n as Yandex sends it: "Song n" by Artist on Album (id 100), three minutes.
func (f *fakeYandex) trackJSON(n int) string {
	avail := ""
	if f.unavailable[strconv.Itoa(n)] {
		avail = `,"available":false`
	}
	if !f.noLyrics[strconv.Itoa(n)] {
		avail += `,"lyricsInfo":{"hasAvailableSyncLyrics":true,"hasAvailableTextLyrics":true}`
	}
	cover := "avatars.example/c/%%"
	if f.distinctCovers {
		cover = fmt.Sprintf("avatars.example/c/%d/%%%%", n)
	}
	return fmt.Sprintf(`{"id":"%d","title":"Song %d","artists":[{"id":3,"name":"Artist"}],`+
		`"albums":[{"id":100,"title":"Album","year":2024,"trackPosition":{"index":%d}}],`+
		`"coverUri":%q,"durationMs":180000%s}`, n, n, n, cover, avail)
}

// songs are songs 1 to n, or topSong first when set. Called with f.mu held.
func (f *fakeYandex) songs(n int) []string {
	var out []string
	if f.topSong != 0 {
		out = append(out, f.trackJSON(f.topSong))
	}
	for i := 1; i <= n; i++ {
		out = append(out, f.trackJSON(i))
	}
	return out
}

// listRequest counts a list's request and waits while listHold is set. Called with f.mu held; it
// lets go of the lock while it waits.
func (f *fakeYandex) listRequest(r *http.Request) {
	if f.listFetches == nil {
		f.listFetches = map[string]int{}
	}
	f.listFetches[r.URL.Path]++
	if h := f.listHold; h != nil {
		f.mu.Unlock()
		<-h
		f.mu.Lock()
	}
}

// songList answers a playlist with n songs and its title. Called with f.mu held.
func (f *fakeYandex) songList(w http.ResponseWriter, r *http.Request, n int, title string) {
	f.listRequest(r)
	if r.URL.Query().Get("rich-tracks") == "false" { // ids only, as the app asks
		var ids []string
		if f.topSong != 0 {
			ids = append(ids, fmt.Sprintf(`{"id":%d,"albumId":100}`, f.topSong))
		}
		for i := 1; i <= n; i++ {
			ids = append(ids, fmt.Sprintf(`{"id":%d,"albumId":100}`, i))
		}
		fmt.Fprintf(w, `{"result":{"title":%q,"tracks":[%s]}}`, title, strings.Join(ids, ","))
		return
	}
	var items []string
	for _, t := range f.songs(n) {
		items = append(items, `{"track":`+t+`}`)
	}
	fmt.Fprintf(w, `{"result":{"tracks":[%s]}}`, strings.Join(items, ","))
}

func (f *fakeYandex) fetchesOf(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listFetches[path]
}
