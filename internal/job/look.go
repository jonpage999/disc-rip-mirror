package job

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"disc-rip/internal/discdb"
	"disc-rip/internal/makemkv"
	"disc-rip/internal/run"
	"disc-rip/internal/tracks"
)

// lookLimit bounds each read of the disc's own files: seconds on a good
// disc, and a bad one costs the match and the hints, not the rip.
const lookLimit = 3 * time.Minute

// isBluray is whether MakeMKV called the disc a Blu-ray. 7-Zip can't read
// most of those: their UDF 2.50 keeps its directory in a partition of its
// own. udfls and udfcat, VideoLAN's (the Containerfile), read it.
func isBluray(d *makemkv.Disc) bool { return strings.Contains(d.Type, "Blu-ray") }

// discFiles is every file on the disc with its size, read from the disc's
// UDF directory: nothing is copied, and copy protection covers the video,
// not the directory.
func discFiles(ctx context.Context, r run.Runner, device string, bluray bool) ([]discdb.File, error) {
	ctx, cancel := context.WithTimeout(ctx, lookLimit)
	defer cancel()
	if bluray {
		out, err := r.Run(ctx, "udfls", device)
		if err != nil {
			return nil, err
		}
		return parseUDF(string(out)), nil
	}
	out, err := r.Run(ctx, "7z", "l", "-slt", "-tudf", device)
	if err != nil {
		return nil, err
	}
	return parseFiles(string(out)), nil
}

// parseUDF reads udfls's listing: "<size> /<path>" a file, a folder with
// no size.
func parseUDF(out string) []discdb.File {
	var files []discdb.File
	for _, line := range strings.Split(out, "\n") {
		size, path, ok := strings.Cut(strings.TrimLeft(line, " "), " /")
		if !ok {
			continue
		}
		if n, err := strconv.ParseInt(size, 10, 64); err == nil {
			files = append(files, discdb.File{Path: path, Size: n})
		}
	}
	return files
}

// parseFiles reads 7-Zip's technical listing: after a line of dashes, a
// block a file, "Path = " first and "Size = " empty for a folder.
func parseFiles(out string) []discdb.File {
	var files []discdb.File
	path, listing := "", false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "----------") {
			listing = true
			continue
		}
		if !listing {
			continue
		}
		if p, ok := strings.CutPrefix(line, "Path = "); ok {
			path = p
		} else if v, ok := strings.CutPrefix(line, "Size = "); ok {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && path != "" {
				files = append(files, discdb.File{Path: path, Size: n})
			}
		}
	}
	return files
}

// look reads what the disc says of itself beyond MakeMKV's list, straight
// from the drive: the content hash TheDiscDB knows it by, and each title's
// default audio, from its navigation files. What can't be read is said and
// done without.
func look(ctx context.Context, r run.Runner, c Config, res *Result) map[int]tracks.Hint {
	c.logf("==> reading the disc's file list")
	files, err := discFiles(ctx, r, c.Device, isBluray(res.Disc))
	if err != nil {
		res.HashErr = "the disc's file list can't be read: " + err.Error()
	} else if res.Hash = discdb.ContentHash(files); res.Hash == "" {
		res.HashErr = "the disc has no VIDEO_TS or BDMV/STREAM files"
	}
	if res.HashErr != "" {
		c.logf("WARNING: %s - no match with TheDiscDB", res.HashErr)
	}
	return navigation(ctx, r, c, res.Disc)
}

// navigation is each title's hint from the disc's navigation files - a
// DVD's IFO files, a Blu-ray's MovieObject.bdmv, all small - taken off it
// into a temporary folder.
func navigation(ctx context.Context, r run.Runner, c Config, disc *makemkv.Disc) map[int]tracks.Hint {
	tmp, err := os.MkdirTemp("", "disc-rip-")
	if err != nil {
		c.logf("WARNING: the disc's default audio can't be read: %v", err)
		return Hints("", disc, c.OriginalLang, c.logf)
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(ctx, lookLimit)
	defer cancel()
	if isBluray(disc) {
		err = movieObject(ctx, r, c.Device, tmp)
	} else if _, err = r.Run(ctx, "7z", "x", "-y", "-tudf", "-o"+tmp, c.Device, "VIDEO_TS/*.IFO"); err != nil {
		err = fmt.Errorf("VIDEO_TS/*.IFO: %w", err)
	}
	if err != nil {
		c.logf("WARNING: the disc's default audio can't be read: %v", err)
	}
	return Hints(tmp, disc, c.OriginalLang, c.logf)
}

// movieObject copies a Blu-ray's BDMV/MovieObject.bdmv beneath dir.
func movieObject(ctx context.Context, r run.Runner, device, dir string) error {
	const name = "BDMV/MovieObject.bdmv"
	b, err := r.Run(ctx, "udfcat", device, "/"+name)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := os.Mkdir(filepath.Join(dir, "BDMV"), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), b, 0o644)
}
