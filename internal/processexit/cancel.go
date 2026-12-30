//go:build linux || darwin

// Package processexit observes child exit without releasing its process ID.
package processexit

import (
	"context"
	"errors"
)

// WaitContext calls kill on cancellation or observation failure. It joins
// any signal in progress before the caller can reap the group leader.
func WaitContext(ctx context.Context, pid int, kill func() error) error {
	done := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { done <- kill() })
	err := Wait(pid)
	if !stop() {
		if signalErr := <-done; signalErr != nil {
			return signalErr
		}
		return ctx.Err()
	}
	if err != nil {
		return errors.Join(err, kill())
	}
	return err
}
