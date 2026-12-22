package run

import (
	"context"
	"fmt"
	"strings"
)

// Fake answers commands for tests: On sees each command line (name and
// arguments joined by spaces) and returns its stdout and error; handled
// false is a command the test didn't expect, an error. Calls records every
// line in order.
type Fake struct {
	On    func(line string) (out []byte, err error, handled bool)
	Calls []string
}

func (f *Fake) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	f.Calls = append(f.Calls, line)
	if f.On != nil {
		if out, err, ok := f.On(line); ok {
			return out, err
		}
	}
	return nil, fmt.Errorf("unexpected command: %s", line)
}
