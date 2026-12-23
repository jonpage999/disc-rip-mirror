// Package mkvmerge keeps a rip's chosen streams and marks them: mkvmerge
// rewrites MakeMKV's file with only the kept tracks, the default audio
// flagged default and forced subtitles flagged forced.
package mkvmerge

import (
	"context"
	"encoding/json"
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

// Match checks MakeMKV wrote every stream of the title, in order - track i
// is stream i (settings.conf selects every stream) - by type, and by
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

// Input is one part of a joined file: its rip, and its plan.
type Input struct {
	Path string
	Plan tracks.Plan
}

// JoinArgs is mkvmerge's command line writing the parts one after another
// into out, each with its plan's tracks alone, a part's nth kept track
// going on after the nth of the part before. The first part's marks are the
// file's.
func JoinArgs(parts []Input, out string) []string {
	args := []string{"-o", out}
	var to []string
	for i, p := range parts {
		args = append(args, options(p.Plan)...)
		if i > 0 {
			args = append(args, "+")
			for n, c := range p.Plan.Keep {
				to = append(to, fmt.Sprintf("%d:%d:%d:%d", i, c.Stream.Index, i-1, parts[i-1].Plan.Keep[n].Stream.Index))
			}
		}
		args = append(args, p.Path)
	}
	return append(args, "--append-to", list(to))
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
