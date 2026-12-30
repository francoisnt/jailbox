//go:build darwin

package gitrelay

import "golang.org/x/sys/unix"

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
