package page

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"disc-rip/internal/run"
)

// Frames is how many stills each title shows, spread through it.
const Frames = 6

// ClipLength is the clip's length.
const ClipLength = 20 * time.Second

// previews makes a title's stills and clip with ffmpeg the first time
// they are asked for, and keeps them in the job's previews folder until
// it is filed. One at a time: this box's CPU is small, and a page open
// on a disc of twenty episodes asks for 120 stills at once.
type previews struct {
	mu sync.Mutex
	r  run.Runner
}

func (p *previews) frame(ctx context.Context, dir string, index, n int, src string, length time.Duration) (string, error) {
	out := filepath.Join(dir, "previews", fmt.Sprintf("title%02d-%d.jpg", index, n))
	at := length * time.Duration(n+1) / (Frames + 1)
	return out, p.make(ctx, out, "ffmpeg", "-nostdin", "-loglevel", "error", "-ss", seconds(at), "-i", src,
		"-frames:v", "1", "-vf", "bwdif=deint=interlaced,scale=-2:180", "-q:v", "4", "-y", out)
}

// clip is ClipLength from a third of the way in, as H.264 and stereo AAC
// in MP4, which every browser plays (a DVD's MPEG-2 and a Blu-ray's
// TrueHD none do). The default audio track, which is the file's first.
func (p *previews) clip(ctx context.Context, dir string, index int, src string, length time.Duration) (string, error) {
	out := filepath.Join(dir, "previews", fmt.Sprintf("title%02d.mp4", index))
	return out, p.make(ctx, out, "ffmpeg", "-nostdin", "-loglevel", "error", "-ss", seconds(length/3), "-i", src,
		"-t", seconds(ClipLength), "-map", "0:v:0", "-map", "0:a:0?", "-sn",
		"-vf", "bwdif=deint=interlaced,scale=-2:540", "-c:v", "libx264", "-preset", "veryfast", "-crf", "26",
		"-c:a", "aac", "-ac", "2", "-b:a", "128k", "-movflags", "+faststart", "-y", out)
}

func (p *previews) make(ctx context.Context, out string, name string, args ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := os.Stat(out); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	// ffmpeg writes to a temporary name, so a stopped one leaves no half
	// file to be served next time.
	tmp := out + ".part" + filepath.Ext(out)
	args[len(args)-1] = tmp
	if _, err := p.r.Run(ctx, name, args...); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, out)
}

func seconds(d time.Duration) string { return fmt.Sprintf("%.3f", d.Seconds()) }
