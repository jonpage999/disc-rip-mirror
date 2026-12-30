// Package naming builds the library's file names (the operator's listings
// and defaults, 2026-12-22; the TMDB id, 2026-12-23 (Wed)):
//
//	Movies/<Title> (<Year>) {tmdb-N}/<Title> (<Year>) {tmdb-N}.mkv
//	TV Shows/<Show> (<Year>) {tmdb-N}/Season NN/<Show> (<Year>) - SxxEyy - <Episode>.mkv
//
// The id is what Plex and Jellyfin match by, so no title is taken for
// another; one typed in without TMDB has none. On an episode's own file
// Jellyfin would read it as the episode's id, so a show's is on its folder
// alone.
//
// A colon becomes " - "; / \ ? * " < > | and control characters are
// dropped, so every name is valid on Windows too; a trailing dot or space
// is removed; anything else is kept as the title has it.
package naming

import (
	"fmt"
	"path"
	"strings"
	"unicode"
)

// Clean makes one name component of a title. Empty means nothing usable
// was left, which callers refuse.
func Clean(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == ':':
			b.WriteString(" - ")
		case strings.ContainsRune(`/\?*"<>|`, r), unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	// A colon written as " - " beside existing spaces ("A : B", "A: B")
	// leaves runs of spaces: one is enough.
	out := strings.Join(strings.Fields(b.String()), " ")
	// "Title: - x" and similar leave a doubled dash.
	for strings.Contains(out, " - - ") {
		out = strings.ReplaceAll(out, " - - ", " - ")
	}
	// A colon at the end leaves a dangling " -".
	for {
		before := out
		out = strings.TrimSuffix(strings.TrimRight(out, ". "), " -")
		if out == before {
			break
		}
	}
	out = strings.TrimLeft(out, " -")
	return out
}

// WithID adds a TMDB id to a film's or a show's name; 0 is none.
func WithID(name string, tmdb int) string {
	if tmdb <= 0 {
		return name
	}
	return fmt.Sprintf("%s {tmdb-%d}", name, tmdb)
}

// Movie is the movie's path beneath the Movies tree.
func Movie(title string, year, tmdb int) (string, error) {
	t := Clean(title)
	if t == "" || year < 1870 || year > 2200 {
		return "", fmt.Errorf("a movie needs a title and a year: %q %d", title, year)
	}
	name := WithID(fmt.Sprintf("%s (%d)", t, year), tmdb)
	return path.Join(name, name+".mkv"), nil
}

// Episode is one episode file, or a run of them in one file (last >
// first), beneath the TV Shows tree. Season 0 is the specials.
type Episode struct {
	Show   string
	Year   int
	TMDB   int // the show's id; 0 when it isn't known
	Season int
	First  int
	Last   int // 0 or First for a single episode
	Title  string
}

// Path is the episode's path beneath the TV Shows tree.
func (e Episode) Path() (string, error) {
	show := Clean(e.Show)
	if show == "" || e.Year < 1870 || e.Year > 2200 || e.Season < 0 || e.First < 1 {
		return "", fmt.Errorf("an episode needs a show, its year, a season and an episode number: %+v", e)
	}
	if e.Last != 0 && e.Last < e.First {
		return "", fmt.Errorf("episode %d-%d runs backwards", e.First, e.Last)
	}
	series := fmt.Sprintf("%s (%d)", show, e.Year)
	code := fmt.Sprintf("S%02dE%02d", e.Season, e.First)
	if e.Last > e.First {
		code += fmt.Sprintf("-E%02d", e.Last)
	}
	file := series + " - " + code
	if t := Clean(e.Title); t != "" {
		file += " - " + t
	}
	return path.Join(WithID(series, e.TMDB), fmt.Sprintf("Season %02d", e.Season), file+".mkv"), nil
}
