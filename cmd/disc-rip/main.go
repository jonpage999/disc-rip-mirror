// disc-rip: DVDs and Blu-rays into the libraries.
//
//	disc-rip info <source>          the titles and the track plan for each
//	disc-rip run --device D --work W  back up, eject, rip and filter one disc
//
// A source is MakeMKV's: dev:/dev/sr1, file:<backup folder>, iso:<file>.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"disc-rip/internal/job"
	"disc-rip/internal/makemkv"
	"disc-rip/internal/run"
	"disc-rip/internal/tracks"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli(ctx, os.Args[1:], run.Exec{Log: os.Stderr}, os.Stdout, os.Stderr, statfs))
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
  disc-rip run --device <dev> --work <dir> [--min-length 2m] [--reserve-gib 50] [--original-language fr]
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
		// a drive read directly gives nothing until it is backed up.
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
		minLen := fs.Duration("min-length", 2*time.Minute, "shorter titles aren't ripped")
		reserve := fs.Uint64("reserve-gib", 50, "GiB the disk keeps free")
		lang := fs.String("original-language", "", "the film's original language (ISO 639-1), a fallback for the default audio")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *dev == "" || *work == "" {
			fmt.Fprint(errOut, usage)
			return 2
		}
		res, err := job.Run(ctx, r, job.Config{
			Device: *dev, Work: *work, MinLength: *minLen, Reserve: *reserve << 30, OriginalLang: *lang,
			Free: free, Now: time.Now, Log: errOut,
		})
		if err != nil {
			fmt.Fprintf(errOut, "error: %v\n", err)
			return 1
		}
		fmt.Fprint(out, res.Text())
		if res.Failed() > 0 {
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
