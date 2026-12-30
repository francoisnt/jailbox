//go:build linux

package gitrelay

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Inspect /proc because kill(-pgid, 0) also counts zombies.
func relayGroupLive(pgid int) (bool, error) {
	processes, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	for _, process := range processes {
		if _, err := strconv.Atoi(process.Name()); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", process.Name(), "stat"))
		if os.IsNotExist(err) || os.IsPermission(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		end := strings.LastIndexByte(string(data), ')')
		if end < 0 {
			continue
		}
		fields := strings.Fields(string(data[end+1:]))
		if len(fields) < 3 {
			continue
		}
		if fields[2] == strconv.Itoa(pgid) && fields[0] != "Z" && fields[0] != "X" {
			return true, nil
		}
	}
	return false, nil
}
