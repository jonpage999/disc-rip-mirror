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

// progress is a filing under way, kept as filing.json in the job's folder
// and written before each step: the files already moved, and the hidden
// copy being made. The account's systemd gives a stop 60 seconds, so a
// deploy or a reboot can cut a filing short; Recover then removes the
// half-made copy, and the next filing goes on from the files moved.
type progress struct {
	Done []Filing `json:"done"`
	Tmp  string   `json:"tmp,omitempty"`
}

func progressPath(dir string) string { return filepath.Join(dir, "filing.json") }

func loadProgress(dir string) progress {
	var p progress
	if b, err := os.ReadFile(progressPath(dir)); err == nil {
		json.Unmarshal(b, &p)
	}
	return p
}

func (p progress) save(dir string) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tmp := progressPath(dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, progressPath(dir))
}

func (p progress) moved(index int) bool {
	for _, f := range p.Done {
		if f.Index == index {
			return true
		}
	}
	return false
}

// Recover tidies what a stop left part-way, in every job of the work
// area: a filing's half-made hidden copy removed, and a title being
// ripped again given its first file back. Run at the page's start.
func Recover(work string, log func(string, ...any)) {
	entries, _ := os.ReadDir(work)
	for _, e := range entries {
		dir := filepath.Join(work, e.Name())
		if p := loadProgress(dir); p.Tmp != "" {
			log("==> %s: removing a copy a stop left half-made: %s", e.Name(), p.Tmp)
			os.Remove(p.Tmp)
			p.Tmp = ""
			p.save(dir)
		}
		olds, _ := filepath.Glob(filepath.Join(dir, "titles", "*.mkv.old"))
		for _, old := range olds {
			first := old[:len(old)-len(".old")]
			log("==> %s: a second rip was cut short - %s is put back", e.Name(), filepath.Base(first))
			os.Remove(first)
			os.Rename(old, first)
		}
		os.RemoveAll(filepath.Join(dir, "raw"))
	}
}

// File moves each planned file into its library - never over a file that
// is there - then records what it wrote and removes the job's backup,
// rips and previews, keeping only its summary, choices and record. A
// failure stops at that file: the files moved before it stay filed, and
// the next filing goes on from there.
func File(res *job.Result, plan []Filing, now time.Time, log func(string, ...any)) error {
	prog := loadProgress(res.Dir)
	done := prog.Done
	record := func() error {
		b, err := json.MarshalIndent(Filed{At: now.UTC(), Files: done}, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(filedPath(res.Dir), append(b, '\n'), 0o644)
	}
	for _, f := range plan {
		if prog.moved(f.Index) {
			continue
		}
		log("==> filing title %d as %s/%s", f.Index, f.Tree, f.Name)
		prog.Tmp = tmpName(f.To)
		if err := prog.save(res.Dir); err != nil {
			return err
		}
		if err := move(f.From, f.To); err != nil {
			prog.Tmp = ""
			prog.save(res.Dir)
			return fmt.Errorf("filing title %d as %s/%s: %w", f.Index, f.Tree, f.Name, err)
		}
		done = append(done, f)
		prog.Done, prog.Tmp = done, ""
		if err := prog.save(res.Dir); err != nil {
			return err
		}
	}
	if err := record(); err != nil {
		return err
	}
	os.Remove(progressPath(res.Dir))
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
	tmp := tmpName(to)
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

// tmpName is the hidden name a copy is made under, beside its target.
func tmpName(to string) string {
	return filepath.Join(filepath.Dir(to), "."+filepath.Base(to)+".part")
}
