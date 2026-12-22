package discdb

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// What a disc is of.
const (
	Movie  = "movie"
	Series = "tv" // tmdb.TV's word, so a match sets the page's kind as it is
)

// Index is what the page needs from TheDiscDB's data: each disc by its
// content hash. The same disc can be in more than one release, so a hash
// holds a list.
type Index struct {
	Version int               `json:"version"`
	Built   time.Time         `json:"built"`
	Commit  string            `json:"commit,omitempty"` // the data repo's commit it was built from
	Discs   map[string][]Disc `json:"discs"`
}

// IndexVersion is the index's format; one of another is read as none.
const IndexVersion = 1

// Disc is one disc of one release.
type Disc struct {
	Kind    string  `json:"kind"` // Movie or Series
	Title   string  `json:"title"`
	Year    int     `json:"year"`
	TMDB    int     `json:"tmdb,omitempty"`
	IMDB    string  `json:"imdb,omitempty"`
	Release string  `json:"release"`          // "Blu-ray (2006)"
	Locale  string  `json:"locale,omitempty"` // en-us
	Disc    int     `json:"disc"`             // its number in the release
	Name    string  `json:"name,omitempty"`   // the disc's own name, "Blu-ray"
	Format  string  `json:"format"`           // DVD, Blu-ray, UHD
	Path    string  `json:"path"`             // its file in the data, for a person to look up
	Titles  []Title `json:"titles"`
}

// Title is one title on a disc, as TheDiscDB recorded it from MakeMKV.
type Title struct {
	Source   string `json:"source,omitempty"`   // a Blu-ray's 00800.mpls, a DVD's title number
	Segments string `json:"segments,omitempty"` // MakeMKV's segment map, "12,13"
	Seconds  int    `json:"seconds"`
	Bytes    int64  `json:"bytes"`
	Type     string `json:"type,omitempty"` // MainMovie, Episode, Extra, Trailer, ...; "" when not said
	Name     string `json:"name,omitempty"`
	Season   int    `json:"season,omitempty"`
	Episode  int    `json:"episode,omitempty"`
}

// The data's own files, as much of them as the index reads.
type metadataFile struct {
	Title       string
	Year        int
	ExternalIds struct{ Tmdb, Imdb string }
}

type releaseFile struct {
	Title, Locale string
	Year          int
}

type discFile struct {
	Index                     int
	Name, Format, ContentHash string
	Titles                    []struct {
		SourceFile, SegmentMap, Duration string
		Size                             int64
		Item                             *struct {
			Title, Type     string
			Season, Episode string
		}
	}
}

// BuildReport is what a build read and what it couldn't.
type BuildReport struct {
	Discs      int      // discs indexed
	Unreadable []string // files that wouldn't parse, and the discs they took with them
}

// Build reads a checkout of TheDiscDB's data (its data/movie and
// data/series folders) into an index. A file that won't parse costs its
// own disc - or, a title's metadata.json, that title's discs - and is in
// the report; Build itself fails only when it finds no disc at all, or
// more unreadable files than a tenth of the discs it found, so a broken or
// emptied copy never replaces a good index.
func Build(fsys fs.FS, now time.Time) (*Index, BuildReport, error) {
	idx := &Index{Version: IndexVersion, Built: now.UTC(), Discs: map[string][]Disc{}}
	var rep BuildReport
	bad := func(p string, err error) { rep.Unreadable = append(rep.Unreadable, fmt.Sprintf("%s: %v", p, err)) }
	for _, kind := range []struct{ dir, kind string }{{"data/movie", Movie}, {"data/series", Series}} {
		titles, err := fs.ReadDir(fsys, kind.dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, rep, err
		}
		for _, t := range titles {
			if !t.IsDir() {
				continue
			}
			tdir := path.Join(kind.dir, t.Name())
			var meta metadataFile
			if err := readJSON(fsys, path.Join(tdir, "metadata.json"), &meta); err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					bad(path.Join(tdir, "metadata.json"), err)
				}
				continue
			}
			tmdbID, _ := strconv.Atoi(meta.ExternalIds.Tmdb)
			discs, _ := fs.Glob(fsys, path.Join(escapeGlob(tdir), "*", "disc[0-9][0-9].json"))
			for _, dp := range discs {
				var rel releaseFile
				if err := readJSON(fsys, path.Join(path.Dir(dp), "release.json"), &rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
					bad(path.Join(path.Dir(dp), "release.json"), err)
					continue
				}
				var df discFile
				if err := readJSON(fsys, dp, &df); err != nil {
					bad(dp, err)
					continue
				}
				if df.ContentHash == "" {
					continue
				}
				d := Disc{Kind: kind.kind, Title: meta.Title, Year: meta.Year, TMDB: tmdbID, IMDB: meta.ExternalIds.Imdb,
					Release: releaseName(rel), Locale: rel.Locale, Disc: df.Index, Name: df.Name,
					Format: format(df.Format), Path: dp}
				for _, ft := range df.Titles {
					tt := Title{Source: ft.SourceFile, Segments: ft.SegmentMap, Seconds: seconds(ft.Duration), Bytes: ft.Size}
					if it := ft.Item; it != nil {
						tt.Type, tt.Name = it.Type, it.Title
						tt.Season, _ = strconv.Atoi(it.Season)
						tt.Episode, _ = strconv.Atoi(it.Episode)
					}
					d.Titles = append(d.Titles, tt)
				}
				h := strings.ToUpper(df.ContentHash)
				idx.Discs[h] = append(idx.Discs[h], d)
				rep.Discs++
			}
		}
	}
	if rep.Discs == 0 {
		return nil, rep, fmt.Errorf("no disc found in the data (%d files unreadable)", len(rep.Unreadable))
	}
	if len(rep.Unreadable) > rep.Discs/10 {
		return nil, rep, fmt.Errorf("%d files unreadable against %d discs read - more than a tenth; the data looks broken", len(rep.Unreadable), rep.Discs)
	}
	for h := range idx.Discs {
		ds := idx.Discs[h]
		sort.Slice(ds, func(i, j int) bool { return ds[i].Path < ds[j].Path })
	}
	return idx, rep, nil
}

func readJSON(fsys fs.FS, p string, v any) error {
	b, err := fs.ReadFile(fsys, p)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// escapeGlob quotes a folder name for fs.Glob: titles have brackets.
func escapeGlob(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)
	return r.Replace(s)
}

func releaseName(r releaseFile) string {
	switch {
	case r.Title == "":
		return ""
	case r.Year == 0:
		return r.Title
	}
	return fmt.Sprintf("%s (%d)", r.Title, r.Year)
}

// format is the data's disc format in one spelling: it has Blu-ray,
// Blu-Ray and blu-ray.
func format(f string) string {
	switch strings.ToLower(f) {
	case "blu-ray":
		return "Blu-ray"
	case "uhd":
		return "UHD"
	case "dvd":
		return "DVD"
	}
	return f
}

// seconds reads the data's "1:38:12"; 0 when it isn't that.
func seconds(s string) int {
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0
	}
	n := 0
	for _, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 {
			return 0
		}
		n = n*60 + v
	}
	return n
}

// Save writes the index through a temporary file, so the page never reads
// half of one.
func (idx *Index) Save(file string) error {
	b, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// Load reads an index. A missing file is fs.ErrNotExist; one of another
// version is an error, never read as empty.
func Load(file string) (*Index, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	idx := &Index{}
	if err := json.Unmarshal(b, idx); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if idx.Version != IndexVersion {
		return nil, fmt.Errorf("%s: index version %d, this disc-rip reads %d", file, idx.Version, IndexVersion)
	}
	return idx, nil
}
