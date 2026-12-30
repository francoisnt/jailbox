package sshport

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

func outgoingRange() (portRange, error) {
	data, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range")
	if err != nil {
		return portRange{}, err
	}
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		return portRange{}, errors.New("invalid net.ipv4.ip_local_port_range")
	}
	first, firstErr := strconv.Atoi(fields[0])
	last, lastErr := strconv.Atoi(fields[1])
	if firstErr != nil || lastErr != nil {
		return portRange{}, errors.New("invalid net.ipv4.ip_local_port_range")
	}
	return checkedRange(first, last)
}
