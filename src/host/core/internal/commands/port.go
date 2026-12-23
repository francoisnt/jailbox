//go:build !jailbox_matrix

package commands

func (l *launch) selectPort() (string, error) { return l.realSelectPort() }

func (l *launch) available() (bool, error) { return l.realAvailable() }
