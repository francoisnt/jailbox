//go:build !jailbox_matrix

package main

func private(args []string) error { return service(args) }
