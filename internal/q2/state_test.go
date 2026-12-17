package q2

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStateWriteSorted(t *testing.T) {
	s := &State{Path: filepath.Join(t.TempDir(), "s.state")}
	if err := s.Write(map[string]string{"note": "a\nb", "hold": "1"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(s.Path)
	if string(b) != "hold=1\nnote=a b\n" {
		t.Fatalf("file %q", b)
	}
}

func TestStateUnchangedNotRewritten(t *testing.T) {
	s := &State{Path: filepath.Join(t.TempDir(), "s.state")}
	kv := map[string]string{"hold": "0"}
	s.Write(kv)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(s.Path, old, old)
	s.Write(kv)
	st, _ := os.Stat(s.Path)
	if !st.ModTime().Equal(old) {
		t.Fatal("rewritten although unchanged")
	}
}
