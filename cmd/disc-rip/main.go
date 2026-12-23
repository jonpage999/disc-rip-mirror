// disc-rip: DVDs and Blu-rays ripped, organised and named.
//
//	disc-rip info <source>          the titles and the track plan for each
//	disc-rip run --device D --work W  read one disc, rip the titles picked, open the tray
//	disc-rip page --work W --outbox O --filer F  the page that organises rips into the outbox
//	disc-rip tidy --movies M --tv T  the renames the naming rule wants, changing nothing
//	disc-rip thediscdb refresh --dir D  TheDiscDB's data fetched afresh and indexed
//
// A source is MakeMKV's: dev:/dev/sr1, file:<backup folder>, iso:<file>.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	iofs "io/fs"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"disc-rip/internal/discdb"
	"disc-rip/internal/job"
	"disc-rip/internal/makemkv"
	"disc-rip/internal/page"
	"disc-rip/internal/run"
	"disc-rip/internal/tidy"
	"disc-rip/internal/tmdb"
	"disc-rip/internal/tracks"
	"disc-rip/internal/tray"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli(ctx, os.Args[1:], run.Exec{Log: os.Stderr}, os.Stdout, os.Stderr, statfs))
}

// serve is the page's listener; tests replace it.
var serve = func(ctx context.Context, addr string, h http.Handler) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}()
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	return nil
}

func statfs(path string) (uint64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return 0, err
	}
	return s.Bavail * uint64(s.Bsize), nil
}

const usage = `usage:
  disc-rip info [--json] [--original-language fr] <source>
  disc-rip run --device <dev> --work <dir> [--all] [--armed <file>] [--event <file>] [--reserve-gib 50] [--original-language fr]
      (reads the disc, waits for its titles to be picked on the page, rips them; --all rips every title;
      with --armed a disc still waiting is let go once that file is gone)
  disc-rip page --work <dir> --outbox <dir> --filer <dir> [--listen 127.0.0.1:8080] [--thediscdb <dir>]
      (PAGE_PASSWORD from the environment, required; TMDB_TOKEN, TMDB's API read access token, for its search)
  disc-rip tidy [--movies <dir>] [--tv <dir>]
  disc-rip thediscdb refresh --dir <dir> [--repo <url>]
      (a refresh that fails keeps the last copy, says so in <dir>/warning, and exits 0)
`

func cli(ctx context.Context, args []string, r run.Runner, out, errOut io.Writer, free func(string) (uint64, error)) int {
	if len(args) == 0 {
		fmt.Fprint(errOut, usage)
		return 2
	}
	switch args[0] {
	case "info":
		fs := flag.NewFlagSet("info", flag.ContinueOnError)
		fs.SetOutput(errOut)
		asJSON := fs.Bool("json", false, "the disc and plans as JSON")
		lang := fs.String("original-language", "", "the film's original language (ISO 639-1), a fallback for the default audio")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 1 {
			fmt.Fprint(errOut, usage)
			return 2
		}
		b, err := r.Run(ctx, "makemkvcon", "-r", "--cache=1", "info", fs.Arg(0))
		if err != nil {
			fmt.Fprintf(errOut, "error: %v\n", err)
			return 1
		}
		d, err := makemkv.Parse(strings.NewReader(string(b)))
		if err != nil {
			fmt.Fprintf(errOut, "error: %v\n", err)
			return 1
		}
		// A backup folder's own navigation gives the disc's default audio;
		// a drive gives it to `run`, not here.
		hints := map[int]tracks.Hint{}
		if dir, ok := strings.CutPrefix(fs.Arg(0), "file:"); ok {
			hints = job.Hints(dir, d, *lang, func(f string, a ...any) { fmt.Fprintf(errOut, f+"\n", a...) })
		}
		hint := func(i int) tracks.Hint {
			if h, ok := hints[i]; ok {
				return h
			}
			return tracks.Hint{DiscRank: -1, OriginalLang: *lang}
		}
		if *asJSON {
			plans := map[int]tracks.Plan{}
			for _, t := range d.Titles {
				plans[t.Index] = tracks.Choose(t, hint(t.Index))
			}
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			enc.Encode(struct {
				Disc  *makemkv.Disc       `json:"disc"`
				Plans map[int]tracks.Plan `json:"plans"`
			}{d, plans})
			return 0
		}
		printInfo(out, d, hint)
		return 0
	case "run":
		fs := flag.NewFlagSet("run", flag.ContinueOnError)
		fs.SetOutput(errOut)
		dev := fs.String("device", "", "the drive")
		work := fs.String("work", "", "the work area")
		reserve := fs.Uint64("reserve-gib", 50, "GiB the disk keeps free")
		lang := fs.String("original-language", "", "the film's original language (ISO 639-1), a fallback for the default audio")
		all := fs.Bool("all", false, "rip every title, asking nothing")
		armed := fs.String("armed", "", "the arming's file: once it is gone, a disc still waiting for its picks is let go")
		event := fs.String("event", "", "a file told when a disc starts and stops waiting")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *dev == "" || *work == "" {
			fmt.Fprint(errOut, usage)
			return 2
		}
		res, err := job.Run(ctx, r, job.Config{
			Device: *dev, Eject: func() error { return tray.Eject(*dev) }, Work: *work, Reserve: *reserve << 30, OriginalLang: *lang,
			All: *all, Armed: *armed, Event: *event,
			Free: free, Now: time.Now, Log: errOut,
		})
		if err != nil {
			fmt.Fprintf(errOut, "error: %v\n", err)
			return 1
		}
		fmt.Fprint(out, res.Text())
		if res.Failed() > 0 || res.Warned() > 0 {
			return 1
		}
		return 0
	case "tidy":
		fl := flag.NewFlagSet("tidy", flag.ContinueOnError)
		fl.SetOutput(errOut)
		movies := fl.String("movies", "", "the Movies library")
		tv := fl.String("tv", "", "the TV Shows library")
		if fl.Parse(args[1:]) != nil || fl.NArg() != 0 || (*movies == "" && *tv == "") {
			fmt.Fprint(errOut, usage)
			return 2
		}
		for _, lib := range []struct {
			name, dir string
			check     func(iofs.FS) (*tidy.Report, error)
		}{{"Movies", *movies, tidy.Movies}, {"TV Shows", *tv, tidy.TV}} {
			if lib.dir == "" {
				continue
			}
			fmt.Fprintf(errOut, "==> reading %s (%s)\n", lib.name, lib.dir)
			rep, err := lib.check(os.DirFS(lib.dir))
			if err != nil {
				fmt.Fprintf(errOut, "error: %v\n", err)
				return 1
			}
			fmt.Fprint(out, rep.Text(lib.name))
		}
		return 0
	case "thediscdb":
		fl := flag.NewFlagSet("thediscdb", flag.ContinueOnError)
		fl.SetOutput(errOut)
		dir := fl.String("dir", "", "the copy's folder")
		repo := fl.String("repo", discdb.Repo, "TheDiscDB's data")
		if len(args) < 2 || args[1] != "refresh" || fl.Parse(args[2:]) != nil || fl.NArg() != 0 || *dir == "" {
			fmt.Fprint(errOut, usage)
			return 2
		}
		// A failed refresh is never a failure of the service: the page goes
		// on with the last copy, or without one, and the warning says so.
		if err := discdb.Refresh(ctx, r, discdb.RefreshConfig{Dir: *dir, Repo: *repo, Now: time.Now, Log: errOut}); err != nil {
			fmt.Fprintf(errOut, "WARNING: %s\n", discdb.Read(*dir).Status())
		}
		return 0
	case "page":
		fs := flag.NewFlagSet("page", flag.ContinueOnError)
		fs.SetOutput(errOut)
		work := fs.String("work", "", "the work area")
		outbox := fs.String("outbox", "", "the outbox: Movies and TV Shows beneath it, as the libraries will have them")
		filer := fs.String("filer", "", "the folder the host's filer watches for plans")
		listen := fs.String("listen", "127.0.0.1:8080", "the address the page listens on")
		discDir := fs.String("thediscdb", "", "the folder of TheDiscDB's copy (thediscdb refresh's --dir)")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *work == "" || *outbox == "" || *filer == "" {
			fmt.Fprint(errOut, usage)
			return 2
		}
		pw := os.Getenv("PAGE_PASSWORD")
		if pw == "" {
			fmt.Fprintln(errOut, "error: no PAGE_PASSWORD - the page moves and deletes rips, so it never runs without one")
			return 2
		}
		s := &page.Server{Work: *work, Lib: page.Libraries{Movies: filepath.Join(*outbox, "Movies"), TV: filepath.Join(*outbox, "TV Shows")}, Filer: *filer, Runner: r,
			Password: pw, Now: time.Now, Log: errOut, DiscDB: *discDir}
		if tok := os.Getenv("TMDB_TOKEN"); tok != "" {
			s.TMDB = tmdb.New(tok)
		} else {
			fmt.Fprintln(errOut, "WARNING: no TMDB_TOKEN - no search; each disc's title is typed in")
		}
		fmt.Fprintf(errOut, "==> the page on %s\n", *listen)
		err := serve(ctx, *listen, s.Handler())
		// A stop waits for a filing still running, as long as the stop
		// allows; one cut short goes on at the next.
		fmt.Fprintln(errOut, "==> waiting for work in progress to finish")
		s.Wait()
		if err != nil {
			fmt.Fprintf(errOut, "error: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprint(errOut, usage)
	return 2
}

func printInfo(w io.Writer, d *makemkv.Disc, hint func(int) tracks.Hint) {
	fmt.Fprintf(w, "%s - %s (%s)\n", d.Volume, d.Name, d.Type)
	for _, t := range d.Titles {
		src := t.SourceFile
		if src == "" {
			src = "title " + t.Original
		}
		fmt.Fprintf(w, "\nTitle %d  %s  %s  %d ch  %.1f GB  segments %s\n", t.Index, src, t.Duration,
			t.Chapters, float64(t.Bytes)/1e9, strings.Join(t.Segments, ","))
		p := tracks.Choose(t, hint(t.Index))
		for _, c := range p.Keep {
			marks := ""
			if c.Default {
				marks += " [default]"
			}
			if c.Forced {
				marks += " [forced]"
			}
			fmt.Fprintf(w, "  keep  %-9s %-4s %-14s %s%s\n", c.Stream.Kind, c.Stream.Lang, c.Stream.Codec, c.Why, marks)
		}
		for _, s := range p.Drop {
			fmt.Fprintf(w, "  drop  %-9s %-4s %-14s\n", s.Kind, s.Lang, s.Codec)
		}
	}
	if len(d.Skipped) > 0 {
		fmt.Fprintf(w, "\nUnder MakeMKV's minimum length, not listed: titles %v\n", d.Skipped)
	}
}
