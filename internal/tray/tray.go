// Package tray opens an optical drive's tray, as music-rip's srcd does.
package tray

// Opens the tray, and makes sure it opened.
//
// The tray is locked whenever udev sees a disc: the host's
// 60-cdrom_id.rules runs `cdrom_id --lock-media` at each of the drive's
// events, so that the drive's own button sends an event rather than
// opening it. The kernel's eject for a CD drive is a bare START STOP UNIT,
// with no unlock first (sr.c's sr_block_ioctl hands CDROMEJECT to
// scsi_ioctl.c, past the cdrom layer that would unlock), so a locked drive
// refuses it - "medium removal prevented", ASC 53h/02h in the kernel's log
// - and the kernel returns that refusal as a positive SCSI status, not an
// error. Seen live, 2026-10-29: srcd's eject "succeeded" and the tray
// stayed shut. So, as util-linux's eject does: unlock, then eject, a
// positive answer a refusal; then ask the drive whether the tray is open.

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// The kernel's CD-ROM interface (linux/cdrom.h), for the tray.
const (
	cdromEject       = 0x5309
	cdromLockDoor    = 0x5329
	cdromDriveStatus = 0x5326
	cdslCurrent      = 0x7fffffff // CDSL_CURRENT: the drive's own slot
	cdsNoDisc        = 1
	cdsTrayOpen      = 2
)

// driveCall is one ioctl on an open drive: the kernel's answer, and its
// error. Tests replace it.
var driveCall = func(fd, request, arg uintptr) (uintptr, error) {
	answer, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, arg)
	if errno != 0 {
		return answer, errno
	}
	return answer, nil
}

// How long Eject waits for the tray to say it is open, and how often it
// asks. Tests shorten them.
var (
	trayWait = 5 * time.Second
	trayPoll = 250 * time.Millisecond
)

// Eject opens device's tray. O_NONBLOCK opens the drive whatever is in it.
func Eject(device string) error {
	f, err := os.OpenFile(device, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return eject(f.Fd())
}

// eject unlocks the tray, opens it, and waits until the drive says it is
// open.
func eject(fd uintptr) error {
	// A drive with no lock says so (EOPNOTSUPP): nothing to unlock.
	if _, err := driveCall(fd, cdromLockDoor, 0); err != nil && !errors.Is(err, syscall.EOPNOTSUPP) {
		if errors.Is(err, syscall.EBUSY) {
			return errors.New("the tray can't be unlocked: another program has the drive open")
		}
		return fmt.Errorf("unlocking the tray: %w", err)
	}
	answer, err := driveCall(fd, cdromEject, 0)
	if err != nil {
		return fmt.Errorf("opening the tray: %w", err)
	}
	if answer != 0 {
		return fmt.Errorf("the drive refused to open the tray (SCSI status %#x) - something holds it locked", answer)
	}
	for deadline := time.Now().Add(trayWait); ; time.Sleep(trayPoll) {
		// Some drives say "no disc" rather than "tray open": either way the
		// disc is out of reach, so the tray opened.
		status, err := driveCall(fd, cdromDriveStatus, cdslCurrent)
		if err == nil && (status == cdsTrayOpen || status == cdsNoDisc) {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("the drive took the eject, but the tray didn't open")
		}
	}
}
