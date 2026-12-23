// Package page is the web page where ripped discs are organised: one row
// per title with its tracks to keep, frames and a short clip to tell titles
// apart, the film or series found on TMDB, each title marked as the film,
// an episode or skipped, and - once the operator has read the list of
// files it will write - the files moved into the outbox under the names
// they will have in the libraries (server-rebuild's
// docs/proposals/video-three-services.md).
package page

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"disc-rip/internal/job"
	"disc-rip/internal/makemkv"
	"disc-rip/internal/naming"
	"disc-rip/internal/tmdb"
	"disc-rip/internal/tracks"
)

// What a title is used as.
const (
	UseSkip    = "skip"
	UseMovie   = "movie"
	UseEpisode = "episode"
)

// Choices are the operator's answers for one job, kept as choices.json in
// its folder so a page closed halfway keeps them.
type Choices struct {
	Kind         string `json:"kind"` // tmdb.Movie or tmdb.TV; "" until chosen
	Title        string `json:"title"`
	Year         int    `json:"year"`
	TMDB         int    `json:"tmdb,omitempty"`
	OriginalLang string `json:"original_language,omitempty"`
	// Episodes are TMDB's episodes of each season the titles name, so an
	// episode's name fills in from its number.
	Episodes map[int][]tmdb.Episode `json:"episodes,omitempty"`
	Titles   map[int]TitleChoice    `json:"titles"`
}

// TitleChoice is one title's answer. Suggested is set by the page's own
// guess and cleared once the operator saves the form.
type TitleChoice struct {
	Use       string `json:"use"`
	Season    int    `json:"season,omitempty"`
	First     int    `json:"first,omitempty"`
	Last      int    `json:"last,omitempty"`
	Name      string `json:"name,omitempty"`
	Suggested bool   `json:"suggested,omitempty"`
	// Matched is an answer set from TheDiscDB's record of the disc; it
	// stays while the operator keeps it.
	Matched bool `json:"matched,omitempty"`
	// Tracks is the operator's own choice of tracks; nil keeps the rule's.
	Tracks *TrackChoice `json:"tracks,omitempty"`
	// Parts are the titles joined on after this one, in order.
	Parts []Part `json:"parts,omitempty"`
}

func choicesPath(dir string) string { return filepath.Join(dir, "choices.json") }

// LoadChoices reads a job's choices; a job with none has empty ones.
func LoadChoices(dir string) (*Choices, error) {
	c := &Choices{Titles: map[int]TitleChoice{}}
	b, err := os.ReadFile(choicesPath(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("%s: %w", choicesPath(dir), err)
	}
	if c.Titles == nil {
		c.Titles = map[int]TitleChoice{}
	}
	return c, nil
}

// Save writes the choices, through a temporary file so a half-written one
// is never read.
func (c *Choices) Save(dir string) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := choicesPath(dir) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, choicesPath(dir))
}

// EpisodeName is TMDB's name for an episode, "" when unknown.
func (c *Choices) EpisodeName(season, number int) string {
	for _, e := range c.Episodes[season] {
		if e.Number == number {
			return e.Name
		}
	}
	return ""
}

// ripped is the job's ripped titles, in title order.
func ripped(res *job.Result) []job.Title {
	var out []job.Title
	for _, t := range res.Titles {
		if t.Status == "ripped" && t.File != "" {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}

// Suggest fills in every ripped title the operator hasn't answered, marked
// as a suggestion: for a film, the longest title is the film and the rest
// are skipped; for a series, the titles within a fifth of the most common
// episode length are episodes 1, 2, ... of season 1 in title order, after
// any the operator has numbered, and the rest are skipped.
func (c *Choices) Suggest(res *job.Result) {
	titles := ripped(res)
	if len(titles) == 0 || c.Kind == "" {
		return
	}
	open := func(i int) bool { t, ok := c.Titles[i]; return !ok || t.Suggested }
	// A title joined onto another of this disc isn't one of its own.
	for _, ch := range c.Titles {
		for _, p := range ch.Parts {
			if p.Job == filepath.Base(res.Dir) {
				titles = slices.DeleteFunc(titles, func(t job.Title) bool { return t.Index == p.Index })
			}
		}
	}
	if len(titles) == 0 {
		return
	}
	switch c.Kind {
	case tmdb.Movie:
		longest := titles[0]
		for _, t := range titles {
			if t.Duration > longest.Duration {
				longest = t
			}
		}
		taken := false
		for _, t := range titles {
			if !open(t.Index) && c.Titles[t.Index].Use == UseMovie {
				taken = true
			}
		}
		for _, t := range titles {
			if !open(t.Index) {
				continue
			}
			use := UseSkip
			if t.Index == longest.Index && !taken {
				use = UseMovie
			}
			c.Titles[t.Index] = TitleChoice{Use: use, Suggested: true}
		}
	case tmdb.TV:
		length := episodeLength(titles)
		next, season := 1, 1
		for _, t := range titles {
			if ch, ok := c.Titles[t.Index]; ok && !ch.Suggested && ch.Use == UseEpisode {
				season = ch.Season
				next = max(next, ch.First+1, ch.Last+1)
			}
		}
		for _, t := range titles {
			if !open(t.Index) {
				continue
			}
			d := t.Duration - length
			if d < 0 {
				d = -d
			}
			if length > 0 && d <= length/5 {
				c.Titles[t.Index] = TitleChoice{Use: UseEpisode, Season: season, First: next,
					Name: c.EpisodeName(season, next), Suggested: true}
				next++
			} else {
				c.Titles[t.Index] = TitleChoice{Use: UseSkip, Suggested: true}
			}
		}
	}
}

// episodeLength is the most common title length, to the minute, among the
// ripped titles of at least ten minutes - a series disc's episodes; the
// "play all" title and extras fall outside it.
func episodeLength(titles []job.Title) time.Duration {
	count := map[time.Duration]int{}
	var best time.Duration
	for _, t := range titles {
		if t.Duration < 10*time.Minute {
			continue
		}
		m := t.Duration.Round(time.Minute)
		count[m]++
		if count[m] > count[best] || (count[m] == count[best] && m < best) {
			best = m
		}
	}
	return best
}

// Flags says what is odd about each title, as words: a title playing the
// same length as another with its segments in a different order (a decoy
// playlist, or the film's other cut).
func Flags(res *job.Result, c *Choices) map[int][]string {
	out := map[int][]string{}
	for _, a := range res.Disc.Titles {
		for _, b := range res.Disc.Titles {
			if a.Index == b.Index || len(a.Segments) == 0 || len(b.Segments) == 0 {
				continue
			}
			d := a.Duration - b.Duration
			if d < 0 {
				d = -d
			}
			same := strings.Join(a.Segments, ",") == strings.Join(b.Segments, ",")
			if d <= time.Second && !same {
				out[a.Index] = append(out[a.Index], fmt.Sprintf(
					"the same length as title %d, its segments in another order: a decoy, or another cut - compare their frames", b.Index))
			}
		}
	}
	return out
}

// Filing is one file the job will write: a title's rip and where it goes.
type Filing struct {
	Index int    `json:"index"`
	From  string `json:"from"`
	To    string `json:"to"`
	Tree  string `json:"tree"` // the library, "Movies" or "TV Shows"
	Name  string `json:"name"` // the path beneath it
	// Tracks is what the file keeps; nil keeps all of them.
	Tracks *tracks.Plan `json:"tracks,omitempty"`
	// Parts are joined on after From, into the one file.
	Parts []PartFile `json:"parts,omitempty"`
	// Notes are what to look at in the file once written.
	Notes []string `json:"notes,omitempty"`
	title makemkv.Title
}

// Libraries are where filed titles go: the outbox's folder for each
// library, holding what video-ingest will move there.
type Libraries struct {
	Movies string
	TV     string
}

// Plan is every file the choices will write, and what stops them being
// written: a title with no name, tracks that can't be what was chosen, two titles to one name, a file the
// outbox already has, a film job with more than one title as the film.
func Plan(res *job.Result, c *Choices, lib Libraries) ([]Filing, []string) {
	var out []Filing
	var problems []string
	if c.Kind == "" {
		return nil, []string{"the disc isn't identified yet: find it on TMDB, or say whether it is a film or a series and give its title and year"}
	}
	movies := 0
	seen := map[string]int{}
	prog := loadProgress(res.Dir)
	name := filepath.Base(res.Dir)
	used := partsUsed(filepath.Dir(res.Dir))
	for _, t := range ripped(res) {
		if prog.moved(t.Index) {
			// Filed by a filing a stop cut short: the next goes on.
			for _, f := range prog.Done {
				if f.Index == t.Index {
					out = append(out, f)
					seen[f.Name] = t.Index
				}
			}
			if c.Titles[t.Index].Use == UseMovie {
				movies++
			}
			continue
		}
		if u := used[Part{name, t.Index}]; len(u) > 0 && u[0].Part != (Part{name, t.Index}) {
			// Its file is the other title's. Filing this disc removes its
			// rips, so one still to be joined comes first.
			if u[0].Job != name && !u[0].Filed {
				problems = append(problems, fmt.Sprintf("title %d is joined onto title %d of %s: file that disc first", t.Index, u[0].Index, u[0].Volume))
			}
			continue
		}
		ch, ok := c.Titles[t.Index]
		if !ok || ch.Use == UseSkip || ch.Use == "" {
			continue
		}
		var rel, tree, root string
		var err error
		switch {
		case ch.Use == UseMovie && c.Kind == tmdb.Movie:
			movies++
			rel, err = naming.Movie(c.Title, c.Year, c.TMDB)
			tree, root = "Movies", lib.Movies
		case ch.Use == UseEpisode && c.Kind == tmdb.TV:
			rel, err = naming.Episode{Show: c.Title, Year: c.Year, TMDB: c.TMDB, Season: ch.Season, First: ch.First, Last: ch.Last, Title: ch.Name}.Path()
			tree, root = "TV Shows", lib.TV
		default:
			err = fmt.Errorf("it is marked %q on a %s disc", ch.Use, kindWord(c.Kind))
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("title %d: %v", t.Index, err))
			continue
		}
		if other, dup := seen[rel]; dup {
			problems = append(problems, fmt.Sprintf("titles %d and %d would both be %s", other, t.Index, rel))
			continue
		}
		seen[rel] = t.Index
		to := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := os.Lstat(to); err == nil {
			problems = append(problems, fmt.Sprintf("title %d: the outbox already has %s/%s - it is never overwritten", t.Index, tree, rel))
			continue
		}
		keep, _, err := TrackPlan(res, t, c)
		if err != nil {
			problems = append(problems, fmt.Sprintf("title %d: %v", t.Index, err))
			continue
		}
		f := Filing{Index: t.Index, From: t.File, To: to, Tree: tree, Name: rel, Tracks: keep}
		if len(ch.Parts) > 0 {
			if f.Parts, err = parts(res, t, c, keep, used); err != nil {
				problems = append(problems, fmt.Sprintf("title %d: %v", t.Index, err))
				continue
			}
		}
		if d := discTitle(res, t.Index); d != nil {
			f.title = *d
		}
		out = append(out, f)
	}
	if movies > 1 {
		problems = append(problems, fmt.Sprintf("%d titles are marked as the film; one is", movies))
	}
	if len(out) == 0 && len(problems) == 0 {
		problems = append(problems, "no title is marked to be filed")
	}
	return out, problems
}

func kindWord(kind string) string {
	if kind == tmdb.TV {
		return "series"
	}
	return "film"
}
