//go:build jailbox_matrix

package commands

// FixtureDigest compares frontend grants with the launcher's own inspection.
func FixtureDigest(args []string) (string, error) {
	l := launch{sandbox: &sandbox{machine: &machine{project: args[0]}}}
	l.Scalars = map[string]string{"SETUP_INPUT_SCRIPT": args[1], "HOME_SETUP_SCRIPT": args[2], "GIT_RELAY": args[6], "GIT_RELAY_PROJECT_CONFIG": args[7]}
	l.Arrays = map[string][]string{"GIT_RELAY_ALLOW": {args[8]}}
	l.scope = args[5]
	if args[9] == "true" {
		l.git = "git"
	}
	return l.inputDigest(args[3], args[4])
}
