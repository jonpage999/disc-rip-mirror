// Package run runs the tools disc-rip drives - makemkvcon, mkvmerge,
// eject - through one interface, so tests replace them.
package run

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// Runner runs one command to its end. Stdout is returned; stderr goes to
// Log as it comes, so a long rip shows its progress.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// Exec runs real commands.
type Exec struct{ Log io.Writer }

func (e Exec) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &out
	if e.Log != nil {
		cmd.Stderr = e.Log
	}
	err := cmd.Run()
	if err != nil {
		return out.Bytes(), fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return out.Bytes(), nil
}
