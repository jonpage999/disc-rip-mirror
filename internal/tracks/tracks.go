// Package tracks decides which of a title's streams a rip keeps, by the
// operator's rule (2026-12-22): the video; every English audio track,
// commentary included; the disc's default audio track, always, kept as the
// default; every English subtitle; and forced subtitles, in any language,
// kept as forced. Everything else is dropped.
package tracks

import (
	"fmt"

	"disc-rip/internal/makemkv"
)

// English is MakeMKV's language code for it.
const English = "eng"

// Choice is one kept stream and how it is marked in the file.
type Choice struct {
	Stream  makemkv.Stream `json:"stream"`
	Default bool           `json:"default"`
	Forced  bool           `json:"forced"`
	Why     string         `json:"why"`
}

// Plan is what a title keeps, and what it drops with why.
type Plan struct {
	Keep []Choice         `json:"keep"`
	Drop []makemkv.Stream `json:"drop"`
}

// Default is the disc's own default audio track: the first audio stream
// in the title, the one a player starts with. A disc doesn't flag one;
// MakeMKV's own "d" marks follow its language preferences, not the disc's.
func Default(t makemkv.Title) (makemkv.Stream, bool) {
	for _, s := range t.Streams {
		if s.Kind == makemkv.Audio && !s.Has(makemkv.FlagCoreAudio) {
			return s, true
		}
	}
	return makemkv.Stream{}, false
}

// Choose applies the rule to one title.
func Choose(t makemkv.Title) Plan {
	var p Plan
	def, hasDef := Default(t)
	video := false
	keptAudio := map[int]bool{}
	for i, s := range t.Streams {
		c := Choice{Stream: s}
		switch s.Kind {
		case makemkv.Video:
			// The main picture only: a Blu-ray 3D title's second view
			// (MVC) is a second video stream nothing here plays.
			if !video {
				video, c.Why = true, "the video"
			}
		case makemkv.Audio:
			switch {
			case s.Has(makemkv.FlagCoreAudio):
				// The AC3 or DTS core MakeMKV splits from an HD track:
				// kept with it, so a player that can't decode TrueHD or
				// DTS-HD plays the core rather than the server
				// transcoding.
				if i > 0 && keptAudio[i-1] && t.Streams[i-1].Has(makemkv.FlagHasCoreAudio) {
					c.Why = "the core of the track before it"
				}
			case hasDef && s.Index == def.Index:
				c.Default, c.Why = true, "the disc's default audio"
			case s.Lang == English && s.Commentary():
				c.Why = "English commentary"
			case s.Lang == English:
				c.Why = "English audio"
			}
			if c.Why != "" {
				keptAudio[i] = true
			}
		case makemkv.Subtitles:
			switch {
			case s.Has(makemkv.FlagForcedSubtitles) && s.Lang == English:
				c.Forced, c.Why = true, "forced English subtitles"
			case s.Has(makemkv.FlagForcedSubtitles) && hasDef && s.Lang != "" && s.Lang == def.Lang:
				c.Forced, c.Why = true, "forced subtitles in the default audio's language"
			case s.Lang == English:
				c.Why = "English subtitles"
			}
		}
		if c.Why == "" {
			p.Drop = append(p.Drop, s)
		} else {
			p.Keep = append(p.Keep, c)
		}
	}
	return p
}

// Check says what makes a plan unfit to rip as it is: no video, or no
// audio at all. A disc like that needs the page's own choice.
func (p Plan) Check() error {
	var video, audio bool
	for _, c := range p.Keep {
		video = video || c.Stream.Kind == makemkv.Video
		audio = audio || c.Stream.Kind == makemkv.Audio
	}
	if !video {
		return fmt.Errorf("no video stream")
	}
	if !audio {
		return fmt.Errorf("no audio stream")
	}
	return nil
}
