package job

import (
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Reading a disc takes MakeMKV minutes (3 for Titanic's first, 2026-12-23
// (Wed)) before there is a list to show: readingFile, in the work area,
// says meanwhile that a disc is being read, and how far. MakeMKV writes its
// own progress to readingLog.
const (
	readingFile = "reading.json"
	readingLog  = "reading.log"
)

// Reading is a disc being read.
type Reading struct {
	Started time.Time `json:"started"`
	What    string    `json:"what,omitempty"` // MakeMKV's words for its step
	Percent int       `json:"percent"`        // of that step
}

// LoadReading is the disc being read into the work area; false for none, or
// for one whose rip died.
func LoadReading(work string, now time.Time) (Reading, bool) {
	var r Reading
	path := filepath.Join(work, readingFile)
	fi, err := os.Stat(path)
	if err != nil || now.Sub(fi.ModTime()) > Stale {
		return r, false
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &r) != nil {
		return r, false
	}
	return r, true
}

// reading keeps readingFile up to date until stopped, which removes it;
// stopping again does nothing.
func (c Config) reading(started time.Time) (stop func()) {
	log := filepath.Join(c.Work, readingLog)
	os.Remove(log)
	say := func() {
		what, percent := parseProgress(log)
		if err := writeJSON(filepath.Join(c.Work, readingFile), Reading{Started: started, What: what, Percent: percent}); err != nil {
			c.logf("WARNING: the page can't be told a disc is being read: %v", err)
		}
	}
	say()
	done, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-done:
				return
			case <-time.After(2 * time.Second):
				say()
			}
		}
	}()
	stopped := false
	return func() {
		if stopped {
			return
		}
		stopped = true
		close(done)
		<-ended
		os.Remove(filepath.Join(c.Work, readingFile))
		os.Remove(log)
	}
}

// parseProgress is the step MakeMKV's progress file is at, and how far:
// PRGT:<code>,<id>,"<step>" names it, PRGV:<part>,<step>,<max> counts it.
func parseProgress(path string) (what string, percent int) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		kind, rest, _ := strings.Cut(line, ":")
		f, err := csv.NewReader(strings.NewReader(rest)).Read()
		if err != nil || len(f) < 3 {
			continue
		}
		switch kind {
		case "PRGT":
			what, percent = f[2], 0
		case "PRGV":
			at, err1 := strconv.Atoi(f[1])
			full, err2 := strconv.Atoi(f[2])
			if err1 == nil && err2 == nil && full > 0 {
				percent = at * 100 / full
			}
		}
	}
	return what, percent
}
