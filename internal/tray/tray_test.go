package tray

import (
	"strings"
	"syscall"
	"testing"
	"time"
)

// Unlocked, then ejected, then asked; a refusal answered as a SCSI status,
// a tray that stays shut and a busy drive are errors, not an open tray.
func TestEject(t *testing.T) {
	real := driveCall
	defer func() { driveCall = real }()
	trayWait, trayPoll = 5*time.Millisecond, time.Millisecond
	for _, c := range []struct {
		name          string
		lockErr       error
		eject, status uintptr
		want          string
	}{
		{"opens", nil, 0, cdsTrayOpen, ""},
		{"no lock on this drive", syscall.EOPNOTSUPP, 0, cdsNoDisc, ""},
		{"refused", nil, 2, 4, "refused to open the tray"},
		{"stays shut", nil, 0, 4, "didn't open"},
		{"busy", syscall.EBUSY, 0, 4, "another program has the drive open"},
	} {
		var order []uintptr
		driveCall = func(_, request, _ uintptr) (uintptr, error) {
			order = append(order, request)
			switch request {
			case cdromLockDoor:
				return 0, c.lockErr
			case cdromEject:
				return c.eject, nil
			}
			return c.status, nil
		}
		err := eject(3)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		if order[0] != cdromLockDoor || (len(order) > 1 && order[1] != cdromEject) {
			t.Errorf("%s: order %#x", c.name, order)
		}
	}
	if err := Eject("/nonexistent/sr0"); err == nil {
		t.Error("a missing drive opened")
	}
}
