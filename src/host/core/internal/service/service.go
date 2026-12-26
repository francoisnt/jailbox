// Package service names jailcore's private operations. They run in their own
// process and outlive or isolate work from the public command that starts them.
package service

import "github.com/francoisnt/jailbox/internal/buildversion"

// Command selects the private operations. It is not a declared public command.
const Command = "service"

// Args returns the arguments that make jailcore run a private operation. The
// receiving program refuses a caller built from another version.
func Args(operation string, args ...string) []string {
	return append([]string{Command, buildversion.Version, operation}, args...)
}
