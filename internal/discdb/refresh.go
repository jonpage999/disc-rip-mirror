package discdb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"disc-rip/internal/run"
)

// Repo is TheDiscDB's data.
const Repo = "https://github.com/TheDiscDb/data.git"

// The files of a copy: the index the page reads, and a line saying what
// is wrong with it - absent when nothing is.
const (
	IndexFile   = "index.json"
	WarningFile = "warning"
	checkout    = "checkout.new"
)

// Only the files the index reads: the JSON is under half of the repo, and
// a disc's .odm.json (its full file list) is most of that.
var sparse = []string{"/data/**/metadata.json", "/data/**/release.json", "/data/**/disc[0-9][0-9].json"}

// RefreshConfig is where the copy lives and what it comes from.
type RefreshConfig struct {
	Dir  string // the copy's folder: IndexFile and WarningFile
	Repo string // Repo when ""
	Now  func() time.Time
	Log  io.Writer
	// Timeout bounds the whole refresh, well inside the unit's own limit,
	// so a fetch that hangs ends as a warning, never as a unit killed with
	// none written. 10 minutes when 0.
	Timeout time.Duration
}

// Refresh fetches TheDiscDB's data afresh - a shallow clone of only the
// JSON the index reads, into a folder of its own - builds the index from
// it, puts the index in place of the last one, and removes the clone. Any
// failure - no network, the repo gone or moved, data that won't parse,
// far fewer discs than last time - keeps the last index as it was and
// writes WarningFile saying so, which the rips notice and the page show;
// a refresh that works removes it.
func Refresh(ctx context.Context, r run.Runner, c RefreshConfig) error {
	if c.Repo == "" {
		c.Repo = Repo
	}
	logf := func(f string, a ...any) {
		if c.Log != nil {
			fmt.Fprintf(c.Log, f+"\n", a...)
		}
	}
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return err
	}
	if c.Timeout == 0 {
		c.Timeout = 10 * time.Minute
	}
	tmp := filepath.Join(c.Dir, checkout)
	defer os.RemoveAll(tmp)
	rctx, cancel := context.WithTimeout(ctx, c.Timeout)
	err := refresh(rctx, r, c, tmp, logf)
	if err != nil && errors.Is(rctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("no end within %s, cut off: %w", c.Timeout, err)
	}
	cancel()
	warning := filepath.Join(c.Dir, WarningFile)
	if err == nil {
		if rmErr := os.Remove(warning); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			return rmErr
		}
		return nil
	}
	have := "the page goes without it"
	if old, lerr := Load(filepath.Join(c.Dir, IndexFile)); lerr == nil {
		have = "the page uses the copy of " + old.Built.Format("2006-01-02T15:04:05Z (Mon)")
	}
	line := fmt.Sprintf("TheDiscDB: the refresh at %s failed (%v) - %s",
		c.Now().UTC().Format("2006-01-02T15:04:05Z (Mon)"), err, have)
	if werr := os.WriteFile(warning+".tmp", []byte(line+"\n"), 0o644); werr != nil {
		return fmt.Errorf("%v; and its warning couldn't be written: %w", err, werr)
	}
	if werr := os.Rename(warning+".tmp", warning); werr != nil {
		return fmt.Errorf("%v; and its warning couldn't be written: %w", err, werr)
	}
	return err
}

func refresh(ctx context.Context, r run.Runner, c RefreshConfig, tmp string, logf func(string, ...any)) error {
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	logf("==> fetching %s (its JSON only, the latest commit)", c.Repo)
	if _, err := r.Run(ctx, "git", "clone", "--quiet", "--depth", "1", "--filter=blob:none", "--sparse",
		"--no-tags", c.Repo, tmp); err != nil {
		return fmt.Errorf("fetching %s: %w - git's own words are in the journal", c.Repo, err)
	}
	if _, err := r.Run(ctx, "git", append([]string{"-C", tmp, "sparse-checkout", "set", "--no-cone"}, sparse...)...); err != nil {
		return fmt.Errorf("fetching the JSON: %w - git's own words are in the journal", err)
	}
	out, err := r.Run(ctx, "git", "-C", tmp, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("reading the commit: %w", err)
	}
	logf("==> building the index")
	idx, rep, err := Build(os.DirFS(tmp), c.Now())
	for _, u := range rep.Unreadable {
		logf("WARNING: unreadable, left out: %s", u)
	}
	if err != nil {
		return err
	}
	idx.Commit = strings.TrimSpace(string(out))
	file := filepath.Join(c.Dir, IndexFile)
	// A copy with under half the discs of the last is a repo emptied or
	// replaced, not a week's changes: the last index stays.
	if old, err := Load(file); err == nil {
		if n := count(old); rep.Discs*2 < n {
			return fmt.Errorf("%d discs against %d last time - the data looks emptied or replaced", rep.Discs, n)
		}
	}
	if err := idx.Save(file); err != nil {
		return err
	}
	logf("ok: %d discs, from commit %s", rep.Discs, idx.Commit)
	return nil
}

func count(idx *Index) int {
	n := 0
	for _, ds := range idx.Discs {
		n += len(ds)
	}
	return n
}

// Copy is the state of the copy the page reads: its index, or why there is
// none, and its warning.
type Copy struct {
	Index   *Index
	Missing bool   // never fetched
	Err     string // an index there but unreadable
	Warning string
}

// Read reads a copy's folder. Nothing in it is ever an error: a copy
// missing or broken is a page without TheDiscDB, said so.
func Read(dir string) Copy {
	var c Copy
	idx, err := Load(filepath.Join(dir, IndexFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c.Missing = true
	case err != nil:
		c.Err = err.Error()
	default:
		c.Index = idx
	}
	if b, err := os.ReadFile(filepath.Join(dir, WarningFile)); err == nil {
		c.Warning = strings.TrimSpace(string(b))
	}
	return c
}

// Status is the copy's state in one line, for the page.
func (c Copy) Status() string {
	switch {
	case c.Warning != "":
		return c.Warning
	case c.Missing:
		return "TheDiscDB: not fetched yet - the page goes without it"
	case c.Err != "":
		return "TheDiscDB: its copy won't read (" + c.Err + ") - the page goes without it"
	}
	return fmt.Sprintf("TheDiscDB: %d discs, the copy of %s", count(c.Index), c.Index.Built.Format("2006-01-02T15:04:05Z (Mon)"))
}
