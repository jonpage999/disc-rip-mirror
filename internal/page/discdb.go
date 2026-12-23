package page

import (
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"disc-rip/internal/discdb"
	"disc-rip/internal/job"
	"disc-rip/internal/tmdb"
)

// discCopy is the TheDiscDB copy the page has read, read again only when
// its index changes: the index is megabytes of JSON.
type discCopy struct {
	mu    sync.Mutex
	mtime time.Time
	size  int64
	read  discdb.Copy
}

func (s *Server) discCopy() discdb.Copy {
	if s.DiscDB == "" {
		return discdb.Copy{Missing: true}
	}
	s.disc.mu.Lock()
	defer s.disc.mu.Unlock()
	fi, err := os.Stat(filepath.Join(s.DiscDB, discdb.IndexFile))
	if err != nil || !fi.ModTime().Equal(s.disc.mtime) || fi.Size() != s.disc.size {
		s.disc.read = discdb.Read(s.DiscDB)
		if err == nil {
			s.disc.mtime, s.disc.size = fi.ModTime(), fi.Size()
		} else {
			s.disc.mtime, s.disc.size = time.Time{}, 0
		}
	} else {
		// The warning is a line: read each time, as the refresh writes it
		// with or without a new index.
		s.disc.read.Warning = discdb.Read(s.DiscDB).Warning
	}
	return s.disc.read
}

// discView is what the page says of TheDiscDB for one job.
type discView struct {
	Status  string // the copy's state, or nothing when it is fine
	Hash    string
	HashErr string
	Matches []discMatch
}

type discMatch struct {
	Rec    discdb.Disc
	Pairs  map[int]discdb.Title
	Paired int
}

// discLookup finds the job's disc in TheDiscDB's copy, by the content hash
// read from it. Never an error: a copy missing, or a disc whose files
// couldn't be read, is a page without a match, said so.
func (s *Server) discLookup(res *job.Result) *discView {
	if s.DiscDB == "" {
		return nil
	}
	cp := s.discCopy()
	v := &discView{}
	if cp.Index == nil || cp.Warning != "" {
		v.Status = cp.Status()
	}
	if cp.Index == nil {
		return v
	}
	if res.Hash == "" {
		if v.HashErr = res.HashErr; v.HashErr == "" {
			v.HashErr = "none was read"
		}
		return v
	}
	v.Hash = res.Hash
	for _, d := range cp.Index.Find(res.Hash) {
		m := discMatch{Rec: d, Pairs: d.Pair(res.Disc.Titles)}
		for _, t := range ripped(res) {
			if _, ok := m.Pairs[t.Index]; ok {
				m.Paired++
			}
		}
		v.Matches = append(v.Matches, m)
	}
	return v
}

// ApplyMatch sets the choices from a TheDiscDB match: the film or series,
// and each ripped title it pairs - the film, an episode with its number
// and name, anything else skipped - marked matched. Titles it doesn't
// pair keep what they had, or the page's suggestion.
func ApplyMatch(c *Choices, d discdb.Disc, pairs map[int]discdb.Title, res *job.Result) {
	if c.Kind != d.Kind {
		c.Titles = map[int]TitleChoice{}
	}
	if c.Kind != d.Kind || c.TMDB != d.TMDB {
		c.Episodes, c.OriginalLang = nil, ""
	}
	c.Kind, c.Title, c.Year, c.TMDB = d.Kind, d.Title, d.Year, d.TMDB
	for _, t := range ripped(res) {
		p, ok := pairs[t.Index]
		if !ok {
			continue
		}
		ch := TitleChoice{Use: UseSkip, Matched: true}
		switch {
		case p.Type == "MainMovie" && d.Kind == discdb.Movie:
			ch.Use = UseMovie
		case p.Type == "Episode" && d.Kind == discdb.Series && p.Episode > 0:
			ch = TitleChoice{Use: UseEpisode, Season: p.Season, First: p.Episode, Name: p.Name, Matched: true}
		}
		ch.Tracks = c.Titles[t.Index].Tracks
		if ch.Use != UseSkip {
			ch.Parts = c.Titles[t.Index].Parts
		}
		c.Titles[t.Index] = ch
	}
}

// useMatch applies the match the operator chose, by its file in the data.
// The film or series's details - its original language, its episodes'
// names - come from TMDB when the page has it; without, TheDiscDB's own.
func (s *Server) useMatch(w http.ResponseWriter, r *http.Request) {
	res, ok := s.load(w, r)
	if !ok {
		return
	}
	c, err := LoadChoices(res.Dir)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	v := s.discLookup(res)
	if v == nil || v.Hash == "" {
		s.fail(w, http.StatusConflict, "TheDiscDB has no match for this disc now")
		return
	}
	var m *discMatch
	for i := range v.Matches {
		if v.Matches[i].Rec.Path == r.FormValue("path") {
			m = &v.Matches[i]
		}
	}
	if m == nil {
		s.fail(w, http.StatusConflict, "TheDiscDB no longer has %q for this disc", r.FormValue("path"))
		return
	}
	d := m.Rec
	ApplyMatch(c, d, m.Pairs, res)
	if s.TMDB != nil && d.TMDB > 0 {
		if det, err := s.TMDB.Details(r.Context(), d.Kind, d.TMDB); err == nil {
			c.OriginalLang = det.OriginalLang
		} else {
			s.logf("WARNING: TMDB's details for %s %d: %v - TheDiscDB's title and year kept", d.Kind, d.TMDB, err)
		}
		if d.Kind == tmdb.TV {
			// Episode names are TMDB's, as everywhere on the page;
			// TheDiscDB's stay where TMDB has none.
			own := map[int]string{}
			for i, ch := range c.Titles {
				if ch.Matched && ch.Use == UseEpisode {
					own[i], ch.Name = ch.Name, ""
					c.Titles[i] = ch
				}
			}
			s.fillNames(r.Context(), c)
			for i, name := range own {
				if ch := c.Titles[i]; ch.Name == "" {
					ch.Name = name
					c.Titles[i] = ch
				}
			}
		}
	}
	if err := c.Save(res.Dir); err != nil {
		s.fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	s.logf("==> %s: identified from TheDiscDB as %s (%d), %s disc %d", filepath.Base(res.Dir), d.Title, d.Year, d.Release, d.Disc)
	s.back(w, r, res, "")
}
