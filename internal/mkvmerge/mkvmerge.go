// Package mkvmerge keeps a rip's chosen streams and marks them: mkvmerge
// rewrites MakeMKV's file with only the kept tracks, the default audio
// flagged default and forced subtitles flagged forced.
package mkvmerge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"disc-rip/internal/makemkv"
	"disc-rip/internal/run"
	"disc-rip/internal/tracks"
)

// Track is one track as `mkvmerge -J` reports it.
type Track struct {
	ID         int    `json:"id"`
	Type       string `json:"type"` // video, audio, subtitles
	Properties struct {
		Language string `json:"language"`
		Default  bool   `json:"default_track"`
		Forced   bool   `json:"forced_track"`
		// Number is the track's own number in the file: MakeMKV's is the
		// stream's index and one.
		Number int `json:"number"`
		// Duration is the track's own, HH:MM:SS.fraction, by the
		// statistics whoever wrote the file left; "" without them.
		Duration string `json:"tag_duration"`
	} `json:"properties"`
}

// File is a file as `mkvmerge -J` reports it.
type File struct {
	Container struct {
		Recognized bool `json:"recognized"`
		Properties struct {
			Duration int64 `json:"duration"` // nanoseconds
		} `json:"properties"`
	} `json:"container"`
	Tracks []Track `json:"tracks"`
}

func (f File) Duration() time.Duration { return time.Duration(f.Container.Properties.Duration) }

// Identify reads a file's tracks.
func Identify(ctx context.Context, r run.Runner, path string) (File, error) {
	var f File
	out, err := r.Run(ctx, "mkvmerge", "-J", path)
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(out, &f); err != nil {
		return f, fmt.Errorf("mkvmerge -J %s: %v", path, err)
	}
	if !f.Container.Recognized {
		return f, fmt.Errorf("mkvmerge doesn't recognise %s", path)
	}
	return f, nil
}

func kindOf(k makemkv.Kind) string {
	switch k {
	case makemkv.Video:
		return "video"
	case makemkv.Audio:
		return "audio"
	case makemkv.Subtitles:
		return "subtitles"
	}
	return string(k)
}

// Written is the title with the streams its file has. MakeMKV lists every
// Blu-ray subtitle twice, the second time with its forced lines alone, and
// leaves that copy out of the file when it is empty (TRON: Legacy, 12 of 30,
// 2026-12-30 (Wed)). The numbers of the tracks it wrote keep the gaps, so
// they say which: nothing but such a copy may be missing. The streams left
// are numbered as the file's tracks are. An error is Match's.
func Written(t makemkv.Title, f File) (makemkv.Title, error) {
	if len(f.Tracks) < len(t.Streams) {
		if left, ok := withoutEmpty(t.Streams, f); ok {
			t.Streams = left
		}
	}
	return t, Match(t, f)
}

func withoutEmpty(streams []makemkv.Stream, f File) ([]makemkv.Stream, bool) {
	var left []makemkv.Stream
	next := 0
	for _, s := range streams {
		if next < len(f.Tracks) && f.Tracks[next].Properties.Number == s.Index+1 {
			s.Index = next
			left = append(left, s)
			next++
		} else if !s.Has(makemkv.FlagDerivedStream) || !s.Has(makemkv.FlagForcedSubtitles) {
			return nil, false
		}
	}
	return left, next == len(f.Tracks)
}

// Match checks MakeMKV wrote every stream of the title, in order - track i
// is stream i (settings.conf selects every stream, and Written leaves out the empty ones)
// - by type, and by
// English where either side says it. Anything else and the plan's track
// numbers would point at the wrong tracks.
func Match(t makemkv.Title, f File) error {
	if len(f.Tracks) != len(t.Streams) {
		return fmt.Errorf("the rip has %d tracks, the title %d streams", len(f.Tracks), len(t.Streams))
	}
	for i, s := range t.Streams {
		tr := f.Tracks[i]
		if tr.Type != kindOf(s.Kind) {
			return fmt.Errorf("track %d is %s, stream %d %s", tr.ID, tr.Type, i, s.Kind)
		}
		if s.Kind != makemkv.Video && (s.Lang == tracks.English) != (tr.Properties.Language == tracks.English) {
			return fmt.Errorf("track %d is %q, stream %d %q", tr.ID, tr.Properties.Language, i, s.Lang)
		}
	}
	return nil
}

// Args is mkvmerge's command line writing out from in with only the
// plan's tracks, marked. Track IDs are stream indexes (Match holds that).
func Args(p tracks.Plan, in, out string) []string {
	return append(append([]string{"-o", out}, options(p)...), in)
}

// Input is one part of a joined file, already cut to the tracks it keeps.
type Input struct {
	Path   string
	Tracks int
	// Over is how far the file runs on past the end of its picture: a
	// subtitle still showing, a longer audio track.
	Over time.Duration
}

// JoinArgs is mkvmerge's command line writing the parts one after another
// into out, a part's nth track going on after the nth of the part before,
// the first part's marks the file's. mkvmerge starts a part where the
// longest track of the one before ends, which holds the picture still for
// as long as that ran over (8 seconds in a trial, 2026-12-23 (Wed)): each
// part is moved back by that. The parts' chapters don't follow, so they are
// left out for a file of them all (Chapters); "" for none.
func JoinArgs(parts []Input, chapters, out string) []string {
	args := []string{"-o", out}
	if chapters != "" {
		args = append(args, "--chapters", chapters)
	}
	var to []string
	for i, p := range parts {
		if i > 0 {
			back := strconv.FormatInt(-parts[i-1].Over.Milliseconds(), 10)
			for n := range p.Tracks {
				args = append(args, "--sync", fmt.Sprintf("%d:%s", n, back))
				to = append(to, fmt.Sprintf("%d:%d:%d:%d", i, n, i-1, n))
			}
		}
		args = append(args, "--no-chapters")
		if i > 0 {
			args = append(args, "+")
		}
		args = append(args, p.Path)
	}
	return append(args, "--append-to", list(to))
}

// Chapters is where a file's chapters start.
func Chapters(ctx context.Context, r run.Runner, path string) ([]time.Duration, error) {
	out, err := r.Run(ctx, "mkvextract", path, "chapters", "--simple")
	if err != nil {
		return nil, err
	}
	var at []time.Duration
	for _, line := range strings.Split(string(out), "\n") {
		if key, val, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.HasPrefix(key, "CHAPTER") && !strings.HasSuffix(key, "NAME") {
			d, err := clock(val)
			if err != nil {
				return nil, err
			}
			at = append(at, d)
		}
	}
	return at, nil
}

// ChaptersFile is chapters starting at the times given, numbered, as
// mkvmerge reads them.
func ChaptersFile(at []time.Duration) string {
	var b strings.Builder
	for i, d := range at {
		fmt.Fprintf(&b, "CHAPTER%02d=%02d:%02d:%02d.%03d\nCHAPTER%02dNAME=Chapter %d\n",
			i+1, int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60, d.Milliseconds()%1000, i+1, i+1)
	}
	return b.String()
}

// clock reads HH:MM:SS.fraction.
func clock(s string) (time.Duration, error) {
	var h, m int
	var sec float64
	if _, err := fmt.Sscanf(strings.ReplaceAll(s, ":", " "), "%d %d %f", &h, &m, &sec); err != nil {
		return 0, fmt.Errorf("%q isn't a time", s)
	}
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(sec*float64(time.Second)), nil
}

// Write runs mkvmerge to write a file. Its exit status 1 is a file written
// with warnings, which are returned: the caller checks the file.
func Write(ctx context.Context, r run.Runner, args []string) (warnings []string, err error) {
	out, err := r.Run(ctx, "mkvmerge", args...)
	var exit interface{ ExitCode() int }
	if err == nil || !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return nil, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if w, ok := strings.CutPrefix(strings.TrimSpace(line), "Warning: "); ok {
			warnings = append(warnings, w)
		}
	}
	return warnings, nil
}

// Picture is how long a file's video track is by its own statistics, which
// every file mkvmerge writes has.
func (f File) Picture() (time.Duration, error) {
	for _, t := range f.Tracks {
		if t.Type != "video" {
			continue
		}
		d, err := clock(t.Properties.Duration)
		if err != nil {
			return 0, fmt.Errorf("the picture's length: %w", err)
		}
		return d, nil
	}
	return 0, errors.New("no video track")
}

// options picks and marks a plan's tracks in the file named next.
func options(p tracks.Plan) []string {
	var video, audio, subs, args []string
	for _, c := range p.Keep {
		id := strconv.Itoa(c.Stream.Index)
		switch c.Stream.Kind {
		case makemkv.Video:
			video = append(video, id)
		case makemkv.Audio:
			audio = append(audio, id)
			args = append(args, "--default-track-flag", id+":"+flag(c.Default))
		case makemkv.Subtitles:
			subs = append(subs, id)
			// No subtitle is shown by default; a forced one is shown
			// when its audio plays, by the forced flag.
			args = append(args, "--default-track-flag", id+":0", "--forced-display-flag", id+":"+flag(c.Forced))
		}
	}
	args = append(args, "--video-tracks", list(video), "--audio-tracks", list(audio))
	if len(subs) == 0 {
		args = append(args, "--no-subtitles")
	} else {
		args = append(args, "--subtitle-tracks", list(subs))
	}
	return args
}

func flag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func list(ids []string) string { return strings.Join(ids, ",") }

// Check holds the written file to the plan: the kept tracks in order,
// the default and forced flags, and its length (CheckLength).
func Check(p tracks.Plan, want time.Duration, f File) error {
	if len(f.Tracks) != len(p.Keep) {
		return fmt.Errorf("written with %d tracks, %d planned", len(f.Tracks), len(p.Keep))
	}
	for i, c := range p.Keep {
		tr := f.Tracks[i]
		if tr.Type != kindOf(c.Stream.Kind) {
			return fmt.Errorf("track %d is %s, planned %s", i, tr.Type, c.Stream.Kind)
		}
		if c.Stream.Kind == makemkv.Audio && tr.Properties.Default != c.Default {
			return fmt.Errorf("track %d default=%v, planned %v", i, tr.Properties.Default, c.Default)
		}
		if c.Stream.Kind == makemkv.Subtitles && tr.Properties.Forced != c.Forced {
			return fmt.Errorf("track %d forced=%v, planned %v", i, tr.Properties.Forced, c.Forced)
		}
	}
	return CheckLength(want, f)
}

// CheckLength holds a file's length to its title's, within a 400th of
// it or two seconds, whichever is more: MakeMKV's own files of 42-minute
// episodes run 2 to 3 seconds over what it lists (2026-12-23 (Wed)).
func CheckLength(want time.Duration, f File) error {
	if (f.Duration() - want).Abs() > max(2*time.Second, want/400) {
		return fmt.Errorf("%s long, the title %s", f.Duration().Round(time.Second), want)
	}
	return nil
}

// TrackLengths says each track's own length, for a file whose length is
// odd: a subtitle shown past the end makes the file longer, not the film.
func (f File) TrackLengths() string {
	var out []string
	for _, t := range f.Tracks {
		if t.Properties.Duration != "" {
			length, _, _ := strings.Cut(t.Properties.Duration, ".")
			out = append(out, fmt.Sprintf("%d %s %s %s", t.ID, t.Type, t.Properties.Language, length))
		}
	}
	return strings.Join(out, ", ")
}

// Already says whether a file is as the plan would write it: the same
// tracks, marked the same. It can be filed as it is.
func Already(p tracks.Plan, want time.Duration, f File) bool {
	for _, tr := range f.Tracks {
		if tr.Type == "subtitles" && tr.Properties.Default {
			return false
		}
	}
	return len(p.Drop) == 0 && Check(p, want, f) == nil
}
