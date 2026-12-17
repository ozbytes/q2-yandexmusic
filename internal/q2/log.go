// Package q2 holds helpers for running as a Q2 Pod card app: the app's log in /tmp, the status file
// Q2 Pod reads, safe writes to the card and whether the card is mounted. Copied from q2-deezer.
package q2

import (
	"log"
	"os"
	"sync"
)

// Logger appends to a file and, once it would pass Max bytes, moves it to <Path>.1 and starts a
// new one, so the log never grows past twice Max. Write never fails, so logging can't stop the app.
type Logger struct {
	Path string
	Max  int64
	mu   sync.Mutex
}

func (l *Logger) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if st, err := os.Stat(l.Path); err == nil && st.Size()+int64(len(p)) > l.Max {
		os.Rename(l.Path, l.Path+".1")
	}
	f, err := os.OpenFile(l.Path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return len(p), nil
	}
	f.Write(p)
	f.Close()
	return len(p), nil
}

// SetupLog sends the standard logger to /tmp/<name>.log (256 KB, then one older file).
func SetupLog(name string) {
	log.SetFlags(log.LstdFlags | log.LUTC)
	log.SetOutput(&Logger{Path: "/tmp/" + name + ".log", Max: 256 << 10})
}
