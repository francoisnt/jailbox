//go:build jailbox_matrix

package commands

import "os"

func (l *launch) selectPort() (string, error) {
	if os.Getenv("CONVERGENCE_ENGINE") == "" {
		return l.realSelectPort()
	}
	if port := os.Getenv("CONVERGENCE_PORT"); port != "" {
		return port, nil
	}
	return "50222", nil
}

func (l *launch) available() (bool, error) {
	if os.Getenv("CONVERGENCE_ENGINE") == "" {
		return l.realAvailable()
	}
	return os.Getenv("CONVERGENCE_PORT_FREE") != "false", nil
}
