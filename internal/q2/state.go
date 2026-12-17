package q2

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// State is a key=value status file rewritten whole (a .tmp, renamed), so a reader never sees half
// of one. Q2 Pod reads it for the app: whether to hold standby off, and the sign-in QR page's
// fields. Values have newlines replaced, as Q2 Pod reads one line per key. Copied from q2-deezer.
type State struct {
	Path string
	mu   sync.Mutex
	last string
}

// Write replaces the file with kv, in key order, when it differs from the last one written.
func (s *State) Write(kv map[string]string) error {
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + strings.NewReplacer("\n", " ", "\r", " ").Replace(kv[k]) + "\n")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if b.String() == s.last {
		return nil
	}
	if err := WriteFile(s.Path, []byte(b.String())); err != nil {
		return err
	}
	s.last = b.String()
	return nil
}

// Remove deletes the file, as the app does when it exits.
func (s *State) Remove() {
	s.mu.Lock()
	defer s.mu.Unlock()
	os.Remove(s.Path)
	s.last = ""
}

// WriteFile writes data aside and renames it into place, synced first when it is on the card, so a
// power cut never leaves half a file.
func WriteFile(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil && OnCard(path) {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// Card is where the card is mounted; tests point it elsewhere.
var Card = "/mnt/mmc"

// OnCard reports whether path is under the card's mount point.
func OnCard(path string) bool {
	rel, err := filepath.Rel(Card, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
