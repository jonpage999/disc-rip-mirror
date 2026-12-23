package page

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"disc-rip/internal/discdb"
	"disc-rip/internal/job"
	"disc-rip/internal/makemkv"
)

// pickRow is one title on the list a disc's titles are picked from.
type pickRow struct {
	makemkv.Title
	Source string
	Picked bool
	Pairs  []*discdb.Title
	// Only are the pieces of video this version alone plays, among the
	// versions of its film.
	Only   []string
	Pieces int
}

// pickGroup is a title, or the versions of one film together.
type pickGroup struct {
	Rows     []pickRow
	Versions bool
}

type pickView struct {
	Name   string
	Res    *job.Result
	Groups []pickGroup
	DiscDB *discView
	State  string // waiting, picked, ripping, gone
	Rip    string // how far a rip has got, in words
	Busy   bool   // refresh the page by itself
}

// ripState is how a disc not ripped yet stands, for the page.
func (s *Server) ripState(dir string) (string, job.Progress) {
	p, at := job.LoadProgress(dir)
	_, picked, _ := job.LoadPicks(dir)
	switch {
	case s.Now().Sub(at) > job.Stale:
		return "gone", p
	case !p.Waiting:
		return "ripping", p
	case picked:
		return "picked", p
	}
	return "waiting", p
}

// ripWords is how far a rip has got: the title, MakeMKV's step and its
// percentage, and for how long.
func ripWords(p job.Progress, now time.Time) string {
	words := fmt.Sprintf("ripping title %d, %d of %d", p.Title, p.N, p.Of)
	if p.Title < 0 {
		words = fmt.Sprintf("ripping all %d titles", p.Of)
	}
	if !p.Started.IsZero() {
		words += fmt.Sprintf(", for %s so far", clock(max(0, now.Sub(p.Started)).Round(time.Second)))
	}
	if p.What != "" {
		words += fmt.Sprintf(" - MakeMKV: %s, %d%%", p.What, p.Percent)
	}
	return words
}

// ripStatus is that in words, for the front page.
func (s *Server) ripStatus(dir string) string {
	st, p := s.ripState(dir)
	switch st {
	case "gone":
		return "stopped before it was ripped"
	case "ripping":
		return ripWords(p, s.Now())
	case "picked":
		return "picked, about to rip"
	}
	return "waiting for you to pick its titles"
}

// versions says whether two titles are versions of one film: a Blu-ray's
// playlists of near the same length - within a tenth - sharing at least
// half the pieces of the longer list. Only a playlist's pieces are the
// disc's own files; a DVD title's are numbered from 1 each time.
func versions(a, b makemkv.Title) bool {
	if a.SourceFile == "" || b.SourceFile == "" || len(a.Segments) == 0 || len(b.Segments) == 0 {
		return false
	}
	if (a.Duration - b.Duration).Abs() > max(a.Duration, b.Duration)/10 {
		return false
	}
	as, bs := pieces(a), pieces(b)
	shared := 0
	for _, x := range as {
		if slices.Contains(bs, x) {
			shared++
		}
	}
	return 2*shared >= max(len(as), len(bs))
}

// pieces is a title's segments with MakeMKV's ranges written out: "4-6" is
// 4, 5 and 6.
func pieces(t makemkv.Title) []string {
	var out []string
	for _, x := range t.Segments {
		a, b, ok := strings.Cut(x, "-")
		from, err1 := strconv.Atoi(a)
		to, err2 := strconv.Atoi(b)
		if !ok || err1 != nil || err2 != nil || to < from || to-from > 9999 {
			out = append(out, x)
			continue
		}
		for n := from; n <= to; n++ {
			out = append(out, strconv.Itoa(n))
		}
	}
	return out
}

// groups puts the versions of a film together, everything in disc order.
func groups(titles []makemkv.Title) [][]makemkv.Title {
	var out [][]makemkv.Title
next:
	for _, t := range titles {
		for i := range out {
			if slices.ContainsFunc(out[i], func(o makemkv.Title) bool { return versions(o, t) }) {
				out[i] = append(out[i], t)
				continue next
			}
		}
		out = append(out, []makemkv.Title{t})
	}
	return out
}

func onlyIn(t makemkv.Title, group []makemkv.Title) []string {
	var out []string
	for _, x := range pieces(t) {
		if !slices.ContainsFunc(group, func(o makemkv.Title) bool { return o.Index != t.Index && slices.Contains(pieces(o), x) }) {
			out = append(out, x)
		}
	}
	return out
}

func (s *Server) pickPage(w http.ResponseWriter, res *job.Result) {
	v := pickView{Name: filepath.Base(res.Dir), Res: res, DiscDB: s.discLookup(res)}
	st, prog := s.ripState(res.Dir)
	v.State, v.Rip = st, ripWords(prog, s.Now())
	v.Busy = v.State == "picked" || v.State == "ripping"
	picks, answered, _ := job.LoadPicks(res.Dir)
	for _, g := range groups(res.Disc.Titles) {
		pg := pickGroup{Versions: len(g) > 1}
		for _, t := range g {
			row := pickRow{Title: t, Source: t.SourceFile, Only: onlyIn(t, g), Pieces: len(pieces(t)), Picked: answered && slices.Contains(picks.Titles, t.Index)}
			if row.Source == "" {
				row.Source = "title " + t.Original
			}
			if v.DiscDB != nil {
				for _, m := range v.DiscDB.Matches {
					if p, ok := m.Pairs[t.Index]; ok {
						row.Pairs = append(row.Pairs, &p)
						// The film or an episode by TheDiscDB's record is
						// ticked for them; extras are usually dropped.
						if !answered && (p.Type == "MainMovie" || p.Type == "Episode") {
							row.Picked = true
						}
					}
				}
			}
			pg.Rows = append(pg.Rows, row)
		}
		v.Groups = append(v.Groups, pg)
	}
	s.render(w, "pick.html", v)
}

// listed finds a disc whose rip hasn't ended by its folder's name.
func (s *Server) listed(name string) (*job.Result, bool) {
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return nil, false
	}
	dir := filepath.Join(s.Work, name)
	if _, err := job.Load(dir); err == nil {
		return nil, false
	}
	res, err := job.LoadListed(dir)
	return res, err == nil
}

// pick leaves the titles ticked for video-rip, which is waiting for them.
func (s *Server) pick(w http.ResponseWriter, r *http.Request) {
	res, ok := s.listed(r.PathValue("name"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	if st, _ := s.ripState(res.Dir); st != "waiting" {
		s.back(w, r, res, "")
		return
	}
	var titles []int
	if r.Form.Get("do") != "none" {
		for _, v := range r.Form["title"] {
			n, err := strconv.Atoi(v)
			if err != nil {
				s.fail(w, http.StatusBadRequest, "%q isn't a title", v)
				return
			}
			titles = append(titles, n)
		}
		if len(titles) == 0 {
			s.fail(w, http.StatusBadRequest, "no title is ticked - to rip none, use its own button")
			return
		}
	}
	if err := job.WritePicks(res, titles); err != nil {
		s.fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	s.logf("==> %s: picked titles %v", filepath.Base(res.Dir), titles)
	if len(titles) == 0 {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.back(w, r, res, "")
}

// forget removes the folder of a disc whose rip died; the next rip would.
func (s *Server) forget(w http.ResponseWriter, r *http.Request) {
	res, ok := s.listed(r.PathValue("name"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if st, _ := s.ripState(res.Dir); st != "gone" {
		s.fail(w, http.StatusConflict, "video-rip still has this disc")
		return
	}
	// Its finished titles are kept, and the disc is one to organise.
	if job.Recover(res.Dir) {
		s.back(w, r, res, "")
		return
	}
	if err := os.RemoveAll(res.Dir); err != nil {
		s.fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func clock(d time.Duration) string {
	d = d.Round(time.Second)
	return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}

// streamSummary is a title's tracks in a line: "Audio eng, fre; Subtitles eng".
func streamSummary(t makemkv.Title) string {
	var parts []string
	for _, k := range []makemkv.Kind{makemkv.Audio, makemkv.Subtitles} {
		var langs []string
		for _, s := range t.Streams {
			l := s.Lang
			if l == "" {
				l = "unknown"
			}
			if s.Kind == k && !slices.Contains(langs, l) {
				langs = append(langs, l)
			}
		}
		if len(langs) > 0 {
			parts = append(parts, string(k)+" "+strings.Join(langs, ", "))
		}
	}
	return strings.Join(parts, "; ")
}
