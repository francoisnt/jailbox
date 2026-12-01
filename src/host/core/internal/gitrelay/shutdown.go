package gitrelay

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type shutdownStatus string

const (
	shutdownWaiting    shutdownStatus = "waiting"
	shutdownUnverified shutdownStatus = "unverified"
)

// Only the exclusive cache lock holder writes these fixed records. They
// contain no Git output, credentials, checkout paths or destinations.
func writeShutdownStatus(lock *os.File, status shutdownStatus, pid int) {
	if lock.Truncate(0) == nil {
		_, _ = lock.WriteAt([]byte(fmt.Sprintf("%s %d\n", status, pid)), 0)
	}
}

func readShutdownStatus(lock *os.File) (string, error) {
	var data [64]byte
	n, err := lock.ReadAt(data[:], 0)
	if err != nil && err != io.EOF {
		return "", nil // Status is advisory, not a lock ownership decision.
	}
	status, number, ok := strings.Cut(strings.TrimSpace(string(data[:n])), " ")
	pid, err := strconv.Atoi(number)
	if !ok || err != nil || pid <= 0 {
		return "", nil
	}
	switch shutdownStatus(status) {
	case shutdownWaiting:
		return fmt.Sprintf("jailbox: waiting for Git relay process group %d to stop", pid), nil
	case shutdownUnverified:
		return "", fmt.Errorf("cannot verify that Git relay process group %d stopped; relay state remains locked; retry after resolving the host process-list problem", pid)
	default:
		return "", nil
	}
}

// Retirement holds the admission lock only after every supervisor exits.
// While waiting, consult active mirror locks for their shutdown status.
func (state StateLayout) transferShutdownStatus(flock func(int, int) error) (string, error) {
	entries, err := os.ReadDir(state.root)
	if err != nil {
		return "", nil
	}
	var message string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "mirror-") || !strings.HasSuffix(entry.Name(), ".lock") {
			continue
		}
		// Empty locks carry no diagnostic. Do not contend with a normal
		// transfer merely to check for a stale shutdown note.
		info, err := entry.Info()
		if err != nil || info.Size() == 0 {
			continue
		}
		file, err := openPrivateLock(filepath.Join(state.root, entry.Name()), false)
		if err != nil {
			continue
		}
		// Ignore stale status left by an operation that no longer holds
		// its lock. Never unlink or replace a lock inode.
		err = flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == unix.EWOULDBLOCK {
			var status string
			status, err = readShutdownStatus(file)
			if status != "" {
				message = status
			}
			if err != nil {
				file.Close()
				return "", err
			}
		}
		file.Close()
	}
	return message, nil
}
