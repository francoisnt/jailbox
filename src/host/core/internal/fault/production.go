//go:build !jailbox_matrix

// Package fault marks resource operations exercised by the interruption matrix.
package fault

func Do(_ string, operation func() error) error { return operation() }
