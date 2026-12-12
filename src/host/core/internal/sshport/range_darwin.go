package sshport

import "golang.org/x/sys/unix"

func outgoingRange() (portRange, error) {
	first, err := unix.SysctlUint32("net.inet.ip.portrange.first")
	if err != nil {
		return portRange{}, err
	}
	last, err := unix.SysctlUint32("net.inet.ip.portrange.last")
	if err != nil {
		return portRange{}, err
	}
	return checkedRange(int(first), int(last))
}
