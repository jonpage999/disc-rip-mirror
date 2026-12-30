// Package tidy compares the libraries with the naming rule (server-rebuild's
// docs/proposals/video-rip.md, "The libraries' naming") and says, without
// changing anything, what each file and folder would be renamed to - and
// what it can't name, for a hand. Bringing the existing files in line is a
// job of its own (the operator, 2026-12-22); this is its report.
//
//	Movies/<Title> (<Year>) {tmdb-N}/<Title> (<Year>) {tmdb-N}.<ext>
//	TV Shows/<Show> (<Year>) {tmdb-N}/Season NN/<Show> (<Year>) - SxxEyy - <Episode>.<ext>
//
// A folder's TMDB id is kept, as {tmdb-N} from Jellyfin's [tmdbid-N] too;
// one without isn't given one, which would take a lookup.
package tidy

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"disc-rip/internal/naming"
)

// Rename is one rename the rule wants, both paths beneath the library.
type Rename struct {
	From, To string
}

// Report is a library's renames, and what needs a person.
type Report struct {
	Renames []Rename
	Checks  []string // "<path>: <why>"
}

var (
	titleYear = regexp.MustCompile(`^(.*\S)\s*\((\d{4})\)(.*)$`)
	// SxxEyy, with an optional second episode: S01E01-E02, S01E01E02. A
	// second number needs its E: "S01E01 - 33" is episode 1, named "33".
	episodeCode = regexp.MustCompile(`(?i)\bS(\d{1,2})\s*E(\d{1,3})(?:\s*-?\s*E(\d{1,3}))?\b`)
	tmdbID      = regexp.MustCompile(`^\s*(?:\{tmdb-(\d+)\}|\[tmdbid-(\d+)\])$`)
	seasonDir   = regexp.MustCompile(`(?i)^(?:season|series)\s*(\d{1,2})$`)
)

// Video files the rule names; everything else beside them (subtitles,
// .nfo, art) is named with its video when it shares the video's name,
// and otherwise left alone - Jellyfin's and Plex's own files.
var video = map[string]bool{".mkv": true, ".mp4": true, ".m4v": true, ".avi": true, ".ts": true, ".m2ts": true, ".wmv": true, ".mov": true}

// cleanFolder is a "<Title> (<Year>)" folder name under the rule, its TMDB
// id kept, or "" when it carries no year.
func cleanFolder(name string) (title string, year int, clean string) {
	m := titleYear.FindStringSubmatch(name)
	if m == nil {
		return "", 0, ""
	}
	id := 0
	if rest := strings.TrimSpace(m[3]); rest != "" {
		n := tmdbID.FindStringSubmatch(rest)
		if n == nil {
			return "", 0, ""
		}
		id, _ = strconv.Atoi(n[1] + n[2])
	}
	year, _ = strconv.Atoi(m[2])
	title = naming.Clean(m[1])
	if title == "" {
		return "", 0, ""
	}
	return title, year, naming.WithID(fmt.Sprintf("%s (%d)", title, year), id)
}

// companions renames, beside a video, every file sharing its base name
// (Film.en.srt, Film.nfo) to the video's new base name.
func companions(files []string, dir, videoFile, oldBase, newBase string, r *Report) {
	for _, f := range files {
		if f == videoFile || !strings.HasPrefix(f, oldBase+".") {
			continue
		}
		if _, ext := split(f); video[ext] {
			continue
		}
		rest := strings.TrimPrefix(f, oldBase)
		r.Renames = append(r.Renames, Rename{path.Join(dir, f), path.Join(dir, newBase+rest)})
	}
}

func split(name string) (base, ext string) {
	ext = path.Ext(name)
	return strings.TrimSuffix(name, ext), strings.ToLower(ext)
}

// listing is one directory's folders and files, sorted.
func listing(fsys fs.FS, dir string) (dirs, files []string, err error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		} else {
			files = append(files, e.Name())
		}
	}
	sort.Strings(dirs)
	sort.Strings(files)
	return dirs, files, nil
}

// Movies checks a Movies library.
func Movies(fsys fs.FS) (*Report, error) {
	r := &Report{}
	dirs, loose, err := listing(fsys, ".")
	if err != nil {
		return nil, err
	}
	for _, f := range loose {
		if _, ext := split(f); video[ext] {
			r.Checks = append(r.Checks, f+": a film not in a folder of its own")
		}
	}
	for _, d := range dirs {
		_, _, clean := cleanFolder(d)
		if clean == "" {
			r.Checks = append(r.Checks, d+"/: no (year) in the folder's name - the rule needs one")
			continue
		}
		to := clean
		if to != d {
			r.Renames = append(r.Renames, Rename{d, to})
		}
		_, files, err := listing(fsys, d)
		if err != nil {
			return nil, err
		}
		var videos []string
		for _, f := range files {
			if _, ext := split(f); video[ext] {
				videos = append(videos, f)
			}
		}
		if len(videos) != 1 {
			if len(videos) > 1 {
				r.Checks = append(r.Checks, fmt.Sprintf("%s/: %d videos - which is the film (and the rest extras, or other cuts) is a person's call", d, len(videos)))
			}
			continue
		}
		base, ext := split(videos[0])
		if base != clean {
			r.Renames = append(r.Renames, Rename{path.Join(to, videos[0]), path.Join(to, clean+ext)})
			companions(files, to, videos[0], base, clean, r)
		}
	}
	return r, nil
}

// TV checks a TV Shows library.
func TV(fsys fs.FS) (*Report, error) {
	r := &Report{}
	shows, _, err := listing(fsys, ".")
	if err != nil {
		return nil, err
	}
	for _, show := range shows {
		title, year, clean := cleanFolder(show)
		if clean == "" {
			r.Checks = append(r.Checks, show+"/: no (year) in the show's name - the rule needs one")
			continue
		}
		showTo := clean
		if showTo != show {
			r.Renames = append(r.Renames, Rename{show, showTo})
		}
		seasons, loose, err := listing(fsys, show)
		if err != nil {
			return nil, err
		}
		for _, f := range loose {
			if _, ext := split(f); video[ext] {
				r.Checks = append(r.Checks, path.Join(show, f)+": an episode not in a season folder")
			}
		}
		for _, s := range seasons {
			n := -1
			if m := seasonDir.FindStringSubmatch(s); m != nil {
				n, _ = strconv.Atoi(m[1])
			} else if strings.EqualFold(s, "specials") {
				n = 0
			}
			if n < 0 {
				r.Checks = append(r.Checks, path.Join(show, s)+"/: not a season folder (Season NN, or Specials)")
				continue
			}
			seasonTo := path.Join(showTo, fmt.Sprintf("Season %02d", n))
			if seasonTo != path.Join(showTo, s) {
				r.Renames = append(r.Renames, Rename{path.Join(showTo, s), seasonTo})
			}
			_, files, err := listing(fsys, path.Join(show, s))
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				base, ext := split(f)
				if !video[ext] {
					continue
				}
				m := episodeCode.FindStringSubmatchIndex(base)
				if m == nil {
					r.Checks = append(r.Checks, path.Join(show, s, f)+": no SxxEyy in its name")
					continue
				}
				season, _ := strconv.Atoi(base[m[2]:m[3]])
				first, _ := strconv.Atoi(base[m[4]:m[5]])
				last := 0
				if m[6] >= 0 {
					last, _ = strconv.Atoi(base[m[6]:m[7]])
				}
				if season != n {
					r.Checks = append(r.Checks, fmt.Sprintf("%s: season %d's episode in the Season %02d folder", path.Join(show, s, f), season, n))
					continue
				}
				// The episode's name is what follows its code, less the
				// separator before it.
				name := strings.TrimLeft(base[m[1]:], " -._")
				ep := naming.Episode{Show: title, Year: year, Season: season, First: first, Last: last, Title: name}
				p, err := ep.Path()
				if err != nil {
					r.Checks = append(r.Checks, fmt.Sprintf("%s: %v", path.Join(show, s, f), err))
					continue
				}
				newBase := strings.TrimSuffix(path.Base(p), ".mkv")
				if newBase != base {
					r.Renames = append(r.Renames, Rename{path.Join(seasonTo, f), path.Join(seasonTo, newBase+ext)})
					companions(files, seasonTo, f, base, newBase, r)
				}
			}
		}
	}
	return r, nil
}

// Text is the report for a person: a library's renames in order - a
// folder before what is in it, each path as it stands after the renames
// above it - then what needs a hand.
func (r *Report) Text(library string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d rename(s), %d to check by hand - nothing has been changed\n", library, len(r.Renames), len(r.Checks))
	for _, x := range r.Renames {
		fmt.Fprintf(&b, "  rename  %s\n      ->  %s\n", x.From, x.To)
	}
	for _, c := range r.Checks {
		fmt.Fprintf(&b, "  check   %s\n", c)
	}
	return b.String()
}
