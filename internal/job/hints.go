package job

import (
	"fmt"
	"path/filepath"
	"strconv"

	"disc-rip/internal/bluray"
	"disc-rip/internal/dvd"
	"disc-rip/internal/makemkv"
	"disc-rip/internal/tracks"
)

// Hints is each title's default-audio hint from a backup's own navigation
// - a DVD's IFO files, a Blu-ray's MovieObject.bdmv - with the film's
// original language when known. A file that can't be read gives no hint
// for that title, said in warn, never a stop: the fallbacks still choose.
func Hints(backup string, d *makemkv.Disc, originalLang string, warn func(string, ...any)) map[int]tracks.Hint {
	out := map[int]tracks.Hint{}
	for _, t := range d.Titles {
		out[t.Index] = tracks.Hint{DiscRank: -1, OriginalLang: originalLang}
	}
	switch {
	case exists(filepath.Join(backup, "VIDEO_TS")):
		for _, t := range d.Titles {
			n, err := strconv.Atoi(t.Original)
			if err != nil {
				continue
			}
			def, found, err := dvd.DefaultAudio(backup, n)
			if err != nil {
				warn("WARNING: title %d: the disc's default audio can't be read: %v", t.Index, err)
				continue
			}
			if found {
				h := out[t.Index]
				h.DiscRank, h.DiscWhere = def.Rank, def.Where
				out[t.Index] = h
			}
		}
	case exists(filepath.Join(backup, "BDMV", "MovieObject.bdmv")):
		defs, err := bluray.Defaults(backup)
		if err != nil {
			warn("WARNING: the disc's default audio can't be read: %v", err)
			return out
		}
		for _, t := range d.Titles {
			pl, ok := bluray.Playlist(t.SourceFile)
			def, found := defs[pl]
			if ok && found {
				h := out[t.Index]
				// The stream table's numbers start at 1; ranks at 0.
				h.DiscRank, h.DiscWhere = def.Stream-1, fmt.Sprintf("%s, playlist %05d", def.Where, pl)
				out[t.Index] = h
			}
		}
	}
	return out
}
