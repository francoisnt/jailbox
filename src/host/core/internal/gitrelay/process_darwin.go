//go:build darwin

package gitrelay

import "golang.org/x/sys/unix"

// awaitRelayExit blocks until the process exits and leaves it unreaped, so its ID
// and the process group ID it leads stay reserved until the caller reaps it.
// kqueue reports exit separately from reaping. Only the caller reaps this
// child, so a registration that finds no process means it already exited.
func awaitRelayExit(pid int) error {
	kq, err := unix.Kqueue()
	if err != nil {
		return err
	}
	defer unix.Close(kq)
	var change unix.Kevent_t
	unix.SetKevent(&change, pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	change.Fflags = unix.NOTE_EXIT
	events := make([]unix.Kevent_t, 1)
	for {
		n, err := unix.Kevent(kq, []unix.Kevent_t{change}, events, nil)
		switch {
		case err == unix.EINTR:
			continue
		case err == unix.ESRCH:
			return nil
		case err != nil:
			return err
		case n == 1 && events[0].Flags&unix.EV_ERROR != 0:
			if errno := unix.Errno(events[0].Data); errno != unix.ESRCH {
				return errno
			}
			return nil
		case n == 1:
			return nil
		}
	}
}

// Darwin's process table exposes both process group and zombie status.
func relayGroupLive(pgid int) (bool, error) {
	processes, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return false, err
	}
	const szomb = 5 // Darwin's SZOMB process state
	for _, process := range processes {
		if process.Eproc.Pgid == int32(pgid) && process.Proc.P_stat != szomb {
			return true, nil
		}
	}
	return false, nil
}
