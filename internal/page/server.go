package page

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"disc-rip/internal/discdb"
	"disc-rip/internal/job"
	"disc-rip/internal/makemkv"
	"disc-rip/internal/run"
	"disc-rip/internal/tmdb"
)

//go:embed templates/*.html static/*
var files embed.FS

var tmpl = template.Must(template.New("").Funcs(template.FuncMap{
	"gb":   func(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/1e9) },
	"join": strings.Join,
	"seq": func(n int) []int {
		s := make([]int, n)
		for i := range s {
			s[i] = i
		}
		return s
	},
	"clock":   clock,
	"streams": streamSummary,
}).ParseFS(files, "templates/*.html"))

// Server is the page.
type Server struct {
	Work  string
	Lib   Libraries
	Filer string // the hand-off folder the host's filer watches (Handoff)
	// FilerWait is how long a filing waits for the filer's answer; 2
	// minutes when unset - renames take moments.
	FilerWait time.Duration
	TMDB      *tmdb.Client // nil: no search, the title typed in
	Runner    run.Runner
	Password  string
	// LoginDelay is how long a wrong password waits; a second when unset.
	LoginDelay time.Duration
	Now        func() time.Time
	Log        io.Writer
	// DiscDB is the folder of TheDiscDB's copy (discdb.Refresh's): ""
	// for a page without it.
	DiscDB string

	disc    discCopy
	loginMu sync.Mutex
	prev    previews
	mu      sync.Mutex
	state   map[string]*jobState
	wg      sync.WaitGroup
}

// jobState is work running for a job, and how the last one ended.
type jobState struct {
	Busy string
	Err  string
	Done string
}

func (s *Server) handoff() Handoff {
	wait := s.FilerWait
	if wait <= 0 {
		wait = 2 * time.Minute
	}
	return Handoff{Dir: s.Filer, Work: s.Work, Lib: s.Lib, Timeout: wait}
}

func (s *Server) logf(f string, a ...any) {
	if s.Log != nil {
		fmt.Fprintf(s.Log, f+"\n", a...)
	}
}

// Handler is the page's routes, behind its password.
func (s *Server) Handler() http.Handler {
	s.prev.r = s.Runner
	s.state = map[string]*jobState{}
	m := http.NewServeMux()
	m.Handle("GET /static/", http.FileServerFS(files))
	m.HandleFunc("GET /login", s.loginPage)
	m.HandleFunc("POST /login", s.login)
	m.HandleFunc("POST /logout", s.logout)
	m.HandleFunc("GET /{$}", s.index)
	m.HandleFunc("GET /job/{name}", s.jobPage)
	m.HandleFunc("POST /job/{name}/pick", s.pick)
	m.HandleFunc("POST /job/{name}/forget", s.forget)
	m.HandleFunc("POST /job/{name}/identify", s.identify)
	m.HandleFunc("POST /job/{name}/choose", s.choose)
	m.HandleFunc("POST /job/{name}/thediscdb", s.useMatch)
	m.HandleFunc("GET /job/{name}/review", s.review)
	m.HandleFunc("POST /job/{name}/file", s.file)
	m.HandleFunc("GET /job/{name}/frame/{index}/{n}", s.frame)
	m.HandleFunc("GET /job/{name}/clip/{index}", s.clip)
	return s.guard(m)
}

// Wait waits for work started in the background (tests).
func (s *Server) Wait() { s.wg.Wait() }

// guard refuses a form posted from another site, then sends anyone not
// logged in to the login form - the stylesheet and the form itself excepted.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
				http.Error(w, "refused: a form from another site", http.StatusForbidden)
				return
			}
			if o := r.Header.Get("Origin"); o != "" {
				if u, err := url.Parse(o); err != nil || u.Host != r.Host {
					http.Error(w, "refused: a form from another site", http.StatusForbidden)
					return
				}
			}
		}
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self'; media-src 'self'; style-src 'self'")
		w.Header().Set("Cache-Control", "no-store")
		public := r.URL.Path == "/login" || (r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/static/"))
		if !public && !s.loggedIn(r) {
			if r.Method == http.MethodGet {
				http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
				return
			}
			http.Error(w, "log in first", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// load finds a job by its folder's name: only a folder directly in the
// work area holding a summary.
func (s *Server) load(w http.ResponseWriter, r *http.Request) (*job.Result, bool) {
	name := r.PathValue("name")
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		http.NotFound(w, r)
		return nil, false
	}
	res, err := job.Load(filepath.Join(s.Work, name))
	if err != nil {
		http.NotFound(w, r)
		return nil, false
	}
	if err := res.Recheck(r.Context(), s.Runner); err != nil {
		s.logf("WARNING: %s: its tracks' second look can't be kept: %v", name, err)
	}
	return res, true
}

func (s *Server) stateOf(name string) jobState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.state[name]; st != nil {
		return *st
	}
	return jobState{}
}

// start runs work for a job in the background, one piece of work a job.
func (s *Server) start(name, what string, work func(ctx context.Context) (string, error)) bool {
	s.mu.Lock()
	st := s.state[name]
	if st == nil {
		st = &jobState{}
		s.state[name] = st
	}
	if st.Busy != "" {
		s.mu.Unlock()
		return false
	}
	st.Busy, st.Err, st.Done = what, "", ""
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		done, err := work(context.Background())
		s.mu.Lock()
		defer s.mu.Unlock()
		st.Busy = ""
		if err != nil {
			st.Err = err.Error()
			s.logf("FAIL: %s: %s: %v", name, what, err)
		} else {
			st.Done = done
		}
	}()
	return true
}

// busy says how far a job's work has got.
func (s *Server) busy(name, what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.state[name]; st != nil && st.Busy != "" {
		st.Busy = what
	}
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.ExecuteTemplate(w, name, data); err != nil {
		s.logf("FAIL: rendering %s: %v", name, err)
	}
}

func (s *Server) fail(w http.ResponseWriter, code int, format string, a ...any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	tmpl.ExecuteTemplate(w, "error.html", fmt.Sprintf(format, a...))
}

// jobRow is one job on the front page.
type jobRow struct {
	Name, Volume, Type, Status string
	Ripped                     int
}

// indexView is the front page: the disc being read, if one is, and the jobs.
type indexView struct {
	Reading string
	Rows    []jobRow
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(s.Work)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "can't read the work area: %v", err)
		return
	}
	var rows []jobRow
	used := partsUsed(s.Work)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(s.Work, e.Name())
		res, err := job.Load(dir)
		if err != nil {
			if l, err := job.LoadListed(dir); err == nil {
				rows = append(rows, jobRow{Name: e.Name(), Volume: l.Disc.Volume, Type: l.Disc.Type, Status: s.ripStatus(dir)})
			}
			continue
		}
		row := jobRow{Name: e.Name(), Volume: res.Disc.Volume, Type: res.Disc.Type, Ripped: res.Ripped()}
		switch st := s.stateOf(e.Name()); {
		case st.Busy != "":
			row.Status = "busy: " + st.Busy
		case LoadFiled(dir) != nil:
			row.Status = "filed"
		case res.Ripped() == 0:
			row.Status = "nothing ripped"
		case allUsed(res, used) != "":
			row.Status = "joined onto " + allUsed(res, used) + ", to be filed with it"
		default:
			row.Status = "waiting for a choice"
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name > rows[j].Name })
	v := indexView{Rows: rows}
	if rd, ok := job.LoadReading(s.Work, s.Now()); ok {
		v.Reading = fmt.Sprintf("a disc is being read, for %s so far", clock(s.Now().Sub(rd.Started).Round(time.Second)))
		if rd.What != "" {
			v.Reading += fmt.Sprintf(" - MakeMKV: %s, %d%%", rd.What, rd.Percent)
		}
	}
	s.render(w, "index.html", v)
}

// titleRow is one title on a job's page.
type titleRow struct {
	job.Title
	Source   string
	Segments string
	Disc     *makemkv.Title // as MakeMKV listed it
	Bytes    int64
	Chapters int
	Choice   TitleChoice
	Flags    []string
	// Tracks are the title's, each marked as its plan has it; none when
	// they can't be chosen, KeepAll saying why. TrackErr is what is wrong
	// with the operator's choice.
	Tracks   []trackRow
	KeepAll  string
	TrackErr string
	Yours    bool // the tracks are the operator's choice, not the rule's
	Kept     int
	// Pairs is TheDiscDB's record of the title in each match, by the
	// match's place in the list; nil where it has none.
	Pairs []*discdb.Title
	// Joins are the choices of parts joined on after it; JoinedTo says
	// which title it is itself joined onto.
	Joins    []partSelect
	JoinedTo string
}

type jobView struct {
	Name     string
	Res      *job.Result
	Choices  *Choices
	Titles   []titleRow
	State    jobState
	Filed    *Filed
	Search   bool
	Find     string
	FindKind string
	Found    []tmdb.Result
	FindErr  string
	Frames   int
	DiscDB   *discView // nil when the page runs without TheDiscDB
}

func (s *Server) view(r *http.Request, res *job.Result, c *Choices) jobView {
	name := filepath.Base(res.Dir)
	v := jobView{Name: name, Res: res, Choices: c, State: s.stateOf(name), Filed: LoadFiled(res.Dir),
		Search: s.TMDB != nil, Frames: Frames}
	flags := Flags(res, c)
	if v.Filed == nil {
		v.DiscDB = s.discLookup(res)
	}
	used, options := partsUsed(s.Work), partOptions(s.Work)
	for _, t := range res.Titles {
		row := titleRow{Title: t, Choice: c.Titles[t.Index], Flags: flags[t.Index]}
		if u := used[Part{name, t.Index}]; len(u) > 0 {
			row.JoinedTo = fmt.Sprintf("title %d of %s", u[0].Index, u[0].Volume)
		} else if t.Status == "ripped" {
			row.Joins = partSelects(Part{name, t.Index}, row.Choice.Parts, options)
		}
		if v.DiscDB != nil {
			for _, m := range v.DiscDB.Matches {
				var p *discdb.Title
				if pt, ok := m.Pairs[t.Index]; ok {
					p = &pt
				}
				row.Pairs = append(row.Pairs, p)
			}
		}
		if d := discTitle(res, t.Index); d != nil {
			row.Disc = d
			row.Source, row.Segments, row.Bytes, row.Chapters = d.SourceFile, strings.Join(d.Segments, ","), d.Bytes, d.Chapters
			if row.Source == "" {
				row.Source = "title " + d.Original
			}
			if t.Status == "ripped" {
				p, why, err := TrackPlan(res, t, c)
				row.KeepAll = why
				if err != nil {
					row.TrackErr = err.Error()
				}
				if p != nil {
					row.Tracks, row.Kept, row.Yours = trackRows(*d, *p), len(p.Keep), row.Choice.Tracks != nil
				}
			}
		}
		v.Titles = append(v.Titles, row)
	}
	return v
}

func (s *Server) jobPage(w http.ResponseWriter, r *http.Request) {
	if res, ok := s.listed(r.PathValue("name")); ok {
		s.pickPage(w, res)
		return
	}
	res, ok := s.load(w, r)
	if !ok {
		return
	}
	c, err := LoadChoices(res.Dir)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	c.Suggest(res)
	v := s.view(r, res, c)
	if q := strings.TrimSpace(r.URL.Query().Get("find")); q != "" && s.TMDB != nil {
		v.Find, v.FindKind = q, r.URL.Query().Get("kind")
		v.Found, err = s.TMDB.Search(r.Context(), v.FindKind, q)
		if err != nil {
			v.FindErr = err.Error()
		}
	} else {
		v.Find = res.Disc.Name
		if v.Find == "" {
			v.Find = strings.ReplaceAll(res.Disc.Volume, "_", " ")
		}
	}
	s.render(w, "job.html", v)
}

func (s *Server) back(w http.ResponseWriter, r *http.Request, res *job.Result, to string) {
	http.Redirect(w, r, "/job/"+url.PathEscape(filepath.Base(res.Dir))+to, http.StatusSeeOther)
}

// identify sets the film or series: from a TMDB hit (kind and id), or
// typed in (kind, title, year). A new identity drops the titles' earlier
// answers, which were for the other.
func (s *Server) identify(w http.ResponseWriter, r *http.Request) {
	res, ok := s.load(w, r)
	if !ok {
		return
	}
	c, err := LoadChoices(res.Dir)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	kind := r.FormValue("kind")
	if kind != tmdb.Movie && kind != tmdb.TV {
		s.fail(w, http.StatusBadRequest, "a disc is a film (%q) or a series (%q)", tmdb.Movie, tmdb.TV)
		return
	}
	next := Choices{Kind: kind, Titles: map[int]TitleChoice{}}
	if id, _ := strconv.Atoi(r.FormValue("tmdb")); id > 0 && s.TMDB != nil {
		d, err := s.TMDB.Details(r.Context(), kind, id)
		if err != nil {
			s.fail(w, http.StatusBadGateway, "%v", err)
			return
		}
		next.TMDB, next.Title, next.Year, next.OriginalLang = d.ID, d.Title, d.Year, d.OriginalLang
		if kind == tmdb.TV {
			if eps, err := s.TMDB.Season(r.Context(), id, 1); err == nil {
				next.Episodes = map[int][]tmdb.Episode{1: eps}
			}
		}
	} else {
		next.Title = strings.TrimSpace(r.FormValue("title"))
		next.Year, _ = strconv.Atoi(r.FormValue("year"))
		next.OriginalLang = strings.TrimSpace(r.FormValue("original_language"))
		if next.Title == "" || next.Year == 0 {
			s.fail(w, http.StatusBadRequest, "typed in, a disc needs its title and year")
			return
		}
	}
	if c.Kind == next.Kind {
		next.Titles = c.Titles
	}
	if err := next.Save(res.Dir); err != nil {
		s.fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	s.back(w, r, res, "")
}

// choose saves each title's answer from the form; the page's suggestions
// it carried become the operator's own.
func (s *Server) choose(w http.ResponseWriter, r *http.Request) {
	res, ok := s.load(w, r)
	if !ok {
		return
	}
	c, err := LoadChoices(res.Dir)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	num := func(k string, i int) int { n, _ := strconv.Atoi(r.Form.Get(fmt.Sprintf("%s-%d", k, i))); return n }
	for _, t := range ripped(res) {
		use := r.Form.Get(fmt.Sprintf("use-%d", t.Index))
		switch use {
		case UseSkip, UseMovie, UseEpisode:
		case "":
			continue
		default:
			s.fail(w, http.StatusBadRequest, "title %d: %q is not skip, movie or episode", t.Index, use)
			return
		}
		ch := TitleChoice{Use: use}
		if use == UseEpisode {
			ch.Season, ch.First, ch.Last = num("season", t.Index), num("first", t.Index), num("last", t.Index)
			ch.Name = strings.TrimSpace(r.Form.Get(fmt.Sprintf("name-%d", t.Index)))
			if ch.Last <= ch.First {
				ch.Last = 0
			}
		}
		ch.Tracks = s.formTracks(r.Form, res, t, c)
		if parts, sent := r.Form[fmt.Sprintf("part-%d", t.Index)]; !sent {
			ch.Parts = c.Titles[t.Index].Parts
		} else {
			for _, v := range parts {
				if v == "" {
					continue
				}
				p, ok := parsePart(v)
				if !ok {
					s.fail(w, http.StatusBadRequest, "title %d: %q is not a title to join", t.Index, v)
					return
				}
				ch.Parts = append(ch.Parts, p)
			}
		}
		if use == UseSkip {
			ch.Parts = nil
		}
		// TheDiscDB's answer kept as it was stays marked as its.
		if old := c.Titles[t.Index]; old.Matched && old.Use == ch.Use && old.Season == ch.Season &&
			old.First == ch.First && old.Last == ch.Last {
			ch.Matched = true
		}
		c.Titles[t.Index] = ch
	}
	s.fillNames(r.Context(), c)
	if err := c.Save(res.Dir); err != nil {
		s.fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	if r.Form.Get("next") == "review" {
		s.back(w, r, res, "/review")
		return
	}
	s.back(w, r, res, "")
}

// formTracks is a title's track choice from the form: nil when it is what
// the rule picks, so a title left alone follows the rule once the film's
// original language is known. A form without the title's tracks changes
// nothing.
func (s *Server) formTracks(form url.Values, res *job.Result, t job.Title, c *Choices) *TrackChoice {
	d := discTitle(res, t.Index)
	if form.Get(fmt.Sprintf("tracks-%d", t.Index)) == "" || d == nil {
		return c.Titles[t.Index].Tracks
	}
	nums := func(k string) []int {
		var out []int
		for _, v := range form[fmt.Sprintf("%s-%d", k, t.Index)] {
			if n, err := strconv.Atoi(v); err == nil {
				out = append(out, n)
			}
		}
		slices.Sort(out)
		return out
	}
	ch := TrackChoice{Keep: nums("keep"), Default: -1, Forced: nums("forced")}
	if def := nums("default"); len(def) > 0 {
		ch.Default = def[0]
	}
	rule := asChoice(rulePlan(t, *d, c.OriginalLang))
	if slices.Equal(ch.Keep, rule.Keep) && ch.Default == rule.Default && slices.Equal(ch.Forced, rule.Forced) {
		return nil
	}
	return &ch
}

// fillNames gives each episode with no name TMDB's, fetching the seasons
// the titles name.
func (s *Server) fillNames(ctx context.Context, c *Choices) {
	if c.Kind != tmdb.TV {
		return
	}
	for i, ch := range c.Titles {
		if ch.Use != UseEpisode {
			continue
		}
		if _, have := c.Episodes[ch.Season]; !have && s.TMDB != nil && c.TMDB > 0 {
			if eps, err := s.TMDB.Season(ctx, c.TMDB, ch.Season); err == nil {
				if c.Episodes == nil {
					c.Episodes = map[int][]tmdb.Episode{}
				}
				c.Episodes[ch.Season] = eps
			}
		}
		if ch.Name == "" {
			name := c.EpisodeName(ch.Season, ch.First)
			if ch.Last > ch.First {
				if second := c.EpisodeName(ch.Season, ch.Last); second != "" && name != "" {
					name += " & " + second
				}
			}
			ch.Name = name
			c.Titles[i] = ch
		}
	}
}

type reviewView struct {
	Name     string
	Res      *job.Result
	Choices  *Choices
	Files    []Filing
	Problems []string
	State    jobState
	Filed    *Filed
}

func (s *Server) review(w http.ResponseWriter, r *http.Request) {
	res, ok := s.load(w, r)
	if !ok {
		return
	}
	c, err := LoadChoices(res.Dir)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	name := filepath.Base(res.Dir)
	v := reviewView{Name: name, Res: res, Choices: c, State: s.stateOf(name), Filed: LoadFiled(res.Dir)}
	if v.Filed == nil {
		v.Files, v.Problems = Plan(res, c, s.Lib)
	}
	s.render(w, "review.html", v)
}

// file files the job in the background, through the host's filer.
func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	res, ok := s.load(w, r)
	if !ok {
		return
	}
	if LoadFiled(res.Dir) != nil {
		s.fail(w, http.StatusConflict, "this disc is filed already")
		return
	}
	c, err := LoadChoices(res.Dir)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	plan, problems := Plan(res, c, s.Lib)
	if len(problems) > 0 {
		s.back(w, r, res, "/review")
		return
	}
	name := filepath.Base(res.Dir)
	s.start(name, "filing", func(ctx context.Context) (string, error) {
		if err := File(ctx, s.Runner, res, plan, s.handoff(), s.Now(), func(what string) { s.busy(name, what) }, s.logf); err != nil {
			return "", err
		}
		return fmt.Sprintf("filed %d file(s)", len(plan)), nil
	})
	s.back(w, r, res, "/review")
}

func (s *Server) rippedFile(w http.ResponseWriter, r *http.Request) (*job.Result, job.Title, bool) {
	res, ok := s.load(w, r)
	if !ok {
		return nil, job.Title{}, false
	}
	index, err := strconv.Atoi(r.PathValue("index"))
	if err == nil {
		for _, t := range ripped(res) {
			if t.Index == index {
				if _, err := os.Stat(t.File); err == nil {
					return res, t, true
				}
			}
		}
	}
	http.NotFound(w, r)
	return nil, job.Title{}, false
}

func (s *Server) frame(w http.ResponseWriter, r *http.Request) {
	res, t, ok := s.rippedFile(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 || n >= Frames {
		http.NotFound(w, r)
		return
	}
	out, err := s.prev.frame(r.Context(), res.Dir, t.Index, n, t.File, t.Duration)
	if err != nil {
		http.Error(w, "the frame couldn't be made: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.ServeFile(w, r, out)
}

func (s *Server) clip(w http.ResponseWriter, r *http.Request) {
	res, t, ok := s.rippedFile(w, r)
	if !ok {
		return
	}
	out, err := s.prev.clip(r.Context(), res.Dir, t.Index, t.File, t.Duration)
	if err != nil {
		http.Error(w, "the clip couldn't be made: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.ServeFile(w, r, out)
}
