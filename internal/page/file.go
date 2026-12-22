package page

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"disc-rip/internal/job"
	"disc-rip/internal/makemkv"
	"disc-rip/internal/tracks"
)

const firstTrack = "the default audio: the first track"

// NeedsRerip says whether the job's title in slot i took its first audio
// track as the default only because nothing better was known, and the
// film's original language would now pick another.
func NeedsRerip(res *job.Result, i int, lang string) bool {
	t := res.Titles[i]
	if lang == "" || t.Plan == nil || t.Status != "ripped" {
		return false
	}
	var def *tracks.Choice
	for k := range t.Plan.Keep {
		if t.Plan.Keep[k].Default {
			def = &t.Plan.Keep[k]
		}
	}
	if def == nil || def.Why != firstTrack {
		return false
	}
	title := discTitle(res, t.Index)
	if title == nil {
		return false
	}
	s, _, ok := tracks.Default(*title, tracks.Hint{DiscRank: -1, OriginalLang: lang})
	return ok && s.Index != def.Stream.Index
}

func discTitle(res *job.Result, index int) *makemkv.Title {
	for k := range res.Disc.Titles {
		if res.Disc.Titles[k].Index == index {
			return &res.Disc.Titles[k]
		}
	}
	return nil
}

// Filed is what filing wrote, kept as filed.json in the job's folder.
type Filed struct {
	At    time.Time `json:"at"`
	Files []Filing  `json:"files"`
}

func filedPath(dir string) string { return filepath.Join(dir, "filed.json") }

// LoadFiled reads what a job filed; nil for a job not filed.
func LoadFiled(dir string) *Filed {
	b, err := os.ReadFile(filedPath(dir))
	if err != nil {
		return nil
	}
	var f Filed
	if json.Unmarshal(b, &f) != nil {
		return nil
	}
	return &f
}

// File moves each planned file into its library - never over a file that
// is there - then records what it wrote and removes the job's backup,
// rips and previews, keeping only its summary, choices and record. A
// failure stops at that file: the files moved before it stay filed and
// are recorded, the rest stay in the job.
func File(res *job.Result, plan []Filing, now time.Time, log func(string, ...any)) error {
	var done []Filing
	record := func() error {
		b, err := json.MarshalIndent(Filed{At: now.UTC(), Files: done}, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(filedPath(res.Dir), append(b, '\n'), 0o644)
	}
	for _, f := range plan {
		log("==> filing title %d as %s/%s", f.Index, f.Tree, f.Name)
		if err := move(f.From, f.To); err != nil {
			if len(done) > 0 {
				if rerr := record(); rerr != nil {
					log("WARNING: couldn't record the files filed: %v", rerr)
				}
			}
			return fmt.Errorf("filing title %d as %s/%s: %w", f.Index, f.Tree, f.Name, err)
		}
		done = append(done, f)
	}
	if err := record(); err != nil {
		return err
	}
	for _, d := range []string{"backup", "titles", "previews", "raw"} {
		log("==> removing the job's %s", d)
		if err := os.RemoveAll(filepath.Join(res.Dir, d)); err != nil {
			log("WARNING: couldn't remove %s: %v", filepath.Join(res.Dir, d), err)
		}
	}
	return nil
}

// move puts from at to, refusing a file already there. A hard link and an
// unlink where both are on one mount; across mounts (the container's
// libraries and work area are separate binds, even on one disk) a copy to
// a temporary name beside the target, synced, then linked into place.
func move(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o775); err != nil {
		return err
	}
	err := os.Link(from, to)
	if err == nil {
		return os.Remove(from)
	}
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	tmp := filepath.Join(filepath.Dir(to), "."+filepath.Base(to)+".part")
	if err := copyFile(from, tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Link(tmp, to); err != nil {
		os.Remove(tmp)
		return err
	}
	os.Remove(tmp)
	return os.Remove(from)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o664)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
