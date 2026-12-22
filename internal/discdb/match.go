package discdb

import (
	"strings"
	"time"

	"disc-rip/internal/makemkv"
)

// Find is the discs with this content hash; none for a disc not in the
// data.
func (idx *Index) Find(hash string) []Disc {
	if idx == nil || hash == "" {
		return nil
	}
	return idx.Discs[strings.ToUpper(hash)]
}

// Pair pairs each of the backup's titles with the disc's record of it:
// by its source file and segment map when both sides have them (a
// Blu-ray's playlist), otherwise by length to the second and size to the
// byte - MakeMKV's own figures on both sides. A title is paired only when
// exactly one record fits, so a guess is never a match.
func (d Disc) Pair(titles []makemkv.Title) map[int]Title {
	out := map[int]Title{}
	for _, t := range titles {
		var fits []Title
		segs := strings.Join(t.Segments, ",")
		for _, r := range d.Titles {
			if t.SourceFile != "" && r.Source != "" {
				if t.SourceFile == r.Source && segs == r.Segments {
					fits = append(fits, r)
				}
				continue
			}
			if r.Bytes == t.Bytes && r.Seconds == int(t.Duration.Round(time.Second)/time.Second) {
				fits = append(fits, r)
			}
		}
		if len(fits) == 1 {
			out[t.Index] = fits[0]
		}
	}
	return out
}
