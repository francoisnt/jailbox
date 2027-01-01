// Package configapi declares the public interface shared by both host programs.
// Keep it self-contained so release tooling can print a historical copy offline.
package configapi

import (
	"fmt"
	"regexp"
	"strings"
)

type Key struct {
	Name      string
	Type      string
	Namespace string
	Default   string
}

type Command struct {
	Name      string
	Help      string
	Value     string
	Arguments bool
	Lifecycle bool
}

func (c Command) Label() string {
	if c.Value != "" {
		return c.Name + " " + c.Value
	}
	return c.Name
}

// Type is the wire type or, for connection-info, the accepted value pattern.
type Field struct{ Name, Type string }

type Output struct {
	Fields []Field
	Ignore string
}

type Surface struct {
	Schema            int
	Revision          string
	Keys              []Key
	Jailbox, Jailcore []Command
	Outputs           map[string]Output
	Results           []string
}

const (
	ProxyPort = "8888"

	Fixed    = "none"
	NewKeys  = "new keys"
	Trailing = "trailing fields"
	Optional = "optional fields"

	Applied     = "applied"
	ReviewAgain = "review-again"
)

var keys = []Key{
	{"DEV_IMAGE", "scalar", "machine", ""},
	{"DEV_CONTAINERFILE", "scalar", "machine", ""},
	{"DEV_BUILD_CONTEXT", "scalar", "machine", ""},
	{"DEV_TARGET_STAGE", "scalar", "machine", ""},
	{"MEMORY_LIMIT", "scalar", "machine", "4g"},
	{"CPU_LIMIT", "scalar", "machine", "2"},
	{"PIDS_LIMIT", "scalar", "machine", "256"},
	{"EPHEMERAL_HOME", "scalar", "machine", "false"},
	{"HOME_SETUP_SCRIPT", "scalar", "machine", ""},
	{"SETUP_INPUT_SCRIPT", "scalar", "machine", ""},
	{"GIT_RELAY", "scalar", "machine", "hold"},
	{"GIT_RELAY_PROJECT_CONFIG", "scalar", "machine", "false"},
	{"EGRESS_ALLOW", "array", "machine", ""},
	{"READONLY_PATHS", "array", "machine", ""},
	{"REVIEW_REQUIRED_PATHS", "array", "machine", ""},
	{"PROTECTION_ANCHORS", "array", "machine", ""},
	{"WRITABLE_PATHS", "array", "machine", ""},
	{"GIT_RELAY_ALLOW", "array", "machine", ""},
	{"EDITOR", "scalar", "frontend", ""},
}

// NoPortal indicates that there is no portal directory to open.
const NoPortal = 3

var validateCommand = Command{Name: "validate", Help: "Check configuration and local launch inputs"}
var statusCommand = Command{Name: "status", Help: "Print this project's resource inventory state"}
var shellCommand = Command{Name: "shell", Help: "Open an interactive login shell in a running sandbox"}
var execCommand = Command{Name: "exec", Help: "Run a command: exec [--] CMD [ARG...]", Arguments: true}
var stopCommand = Command{Name: "stop", Help: "Stop and remove this project's jailbox containers, networks, and ephemeral home"}
var resetCommand = Command{Name: "reset", Help: "Save needed home files first. Stop and permanently delete all home contents, keeping the sandbox Git clone and portal"}
var cleanCommand = Command{Name: "--clean", Help: "Save work first. Permanently delete containers, networks, home, portal, runtime state, derived images and the sandbox Git clone, including uncommitted work and unpublished commits"}
var versionCommand = Command{Name: "--version", Help: "Show the build version without reading configuration"}
var helpCommand = Command{Name: "--help", Help: "Show this help"}

func lifecycle(c Command) Command {
	c.Lifecycle = true
	return c
}

var Public = Surface{
	Schema: 1,
	Keys:   keys,
	Jailbox: []Command{
		{Name: "--config", Help: "Load configuration from PATH instead of project jailbox.conf", Value: "PATH"},
		{Name: "init", Help: "Create jailbox.conf and a starter Containerfile if no build file is found"},
		{Name: "--no-editor", Help: "Launch from the config file without opening an editor"},
		validateCommand,
		statusCommand,
		{Name: "portal", Help: "Print and open the host folder shared with /portal"},
		shellCommand,
		execCommand,
		{Name: "review", Help: "Inspect, approve and integrate sandbox commits: review [BRANCH]", Arguments: true},
		stopCommand,
		resetCommand,
		cleanCommand,
		{Name: "--uninstall", Help: "Remove this jailbox installation from the host"},
		versionCommand,
		helpCommand,
	},
	Jailcore: []Command{
		lifecycle(Command{Name: "up", Help: "Launch the sandbox using environment configuration"}),
		lifecycle(stopCommand),
		lifecycle(resetCommand),
		lifecycle(cleanCommand),
		{Name: "portal", Help: "Print the host path of the shared /portal folder"},
		execCommand,
		shellCommand,
		{Name: "project-check", Help: "Check the project directory for jailbox", Arguments: true},
		{Name: "review-prepare", Help: "Prepare checked sandbox commits: review-prepare [BRANCH]", Arguments: true},
		{Name: "review-apply", Help: "Record approval: review-apply BRANCH CANDIDATE TOKEN", Arguments: true},
		{Name: "config-schema", Help: "Print machine configuration key names and types"},
		statusCommand,
		{Name: "connection-info", Help: "Print validated NUL-delimited connection and workspace metadata"},
		validateCommand,
		{Name: "ssh-config", Help: "Print manual SSH config instructions for this project"},
		versionCommand,
		helpCommand,
	},
	Results: []string{Applied, ReviewAgain},
	Outputs: map[string]Output{
		"portal":        {Ignore: Fixed, Fields: []Field{{"path", "^/.+$"}}},
		"project-check": {Ignore: Fixed, Fields: []Field{{"state", "ok|pending|confirm"}, {"directory", "opaque"}}},
		"status":        {Ignore: Fixed, Fields: []Field{{"state", "running|stopped|absent"}}},
		"config-schema": {Ignore: NewKeys, Fields: []Field{{"key", "name"}, {"type", "scalar|array"}}},
		"connection-info": {Ignore: Trailing, Fields: []Field{
			{"ssh_config", "^/.+$"}, {"ssh_host", "^[a-zA-Z0-9][a-zA-Z0-9._-]*$"},
			{"remote_path", "^/.+$"}, {"project_id", "^[0-9a-f]{12}$"},
			{"proxy_url", "^(http://([0-9]{1,3}[.]){3}[0-9]{1,3}:" + ProxyPort + ")?$"},
			{"git_relay", "^(hold|direct)$"}, {"ephemeral_home", "^(true|false)$"},
		}},
		"review-prepare": {Ignore: Optional, Fields: []Field{
			{"branch", "base64"}, {"remote", "base64"}, {"candidate", "string"}, {"token", "string"},
			{"commits", "array"}, {"commits.id", "string"}, {"commits.parent", "string"}, {"commits.changes", "array"},
			{"commits.changes.path", "base64"}, {"commits.changes.status", "string"},
			{"commits.changes.before", "object"}, {"commits.changes.before.mode", "string"}, {"commits.changes.before.id", "string"},
			{"commits.changes.after", "object"}, {"commits.changes.after.mode", "string"}, {"commits.changes.after.id", "string"},
			{"commits.changes.review_required", "boolean"},
			{"files", "array"}, {"files.path", "base64"}, {"files.status", "string"},
			{"launch_inputs", "boolean"}, {"blobs", "map of base64"}, {"omitted_blobs", "map of integers"},
		}},
	},
}

var (
	ScalarKeys, ArrayKeys, FrontendKeys, Defaults, AllDefaults                []string
	CoreCommands, CoreArguments, FrontendCommands, FrontendArguments, Options []string
)

func init() {
	if err := Public.Validate(); err != nil {
		panic(err)
	}
	for _, k := range Public.Keys {
		entry := k.Name + "=" + k.Default
		AllDefaults = append(AllDefaults, entry)
		if k.Namespace == "frontend" {
			FrontendKeys = append(FrontendKeys, k.Name)
			continue
		}
		Defaults = append(Defaults, entry)
		if k.Type == "scalar" {
			ScalarKeys = append(ScalarKeys, k.Name)
		} else {
			ArrayKeys = append(ArrayKeys, k.Name)
		}
	}
	for _, c := range Public.Jailbox {
		if c.Value != "" {
			Options = append(Options, c.Name)
		} else {
			FrontendCommands = append(FrontendCommands, c.Name)
		}
		if c.Arguments {
			FrontendArguments = append(FrontendArguments, c.Name)
		}
	}
	for _, c := range Public.Jailcore {
		CoreCommands = append(CoreCommands, c.Name)
		if c.Arguments {
			CoreArguments = append(CoreArguments, c.Name)
		}
	}
}

var keyName = regexp.MustCompile("^[A-Z][A-Z0-9_]*$")
var cliName = regexp.MustCompile("^-{0,2}[A-Za-z][A-Za-z0-9-]*$")
var index = regexp.MustCompile("_(0|[1-9][0-9]*)$")

func (s Surface) Validate() error {
	if s.Schema != 1 {
		return fmt.Errorf("unsupported public API schema %d", s.Schema)
	}
	if len(s.Keys) == 0 || len(s.Jailbox) == 0 || len(s.Jailcore) == 0 || len(s.Results) == 0 {
		return fmt.Errorf("incomplete public API")
	}
	seen := map[string]string{}
	for _, k := range s.Keys {
		if !keyName.MatchString(k.Name) || seen[k.Name] != "" {
			return fmt.Errorf("invalid or duplicate configuration key %q", k.Name)
		}
		if k.Namespace != "machine" && k.Namespace != "frontend" {
			return fmt.Errorf("invalid namespace for %s", k.Name)
		}
		switch k.Type {
		case "scalar":
			if strings.ContainsAny(k.Default, "\r\n\x00") {
				return fmt.Errorf("invalid default for %s", k.Name)
			}
		case "array":
			if k.Namespace != "machine" || k.Default != "" {
				return fmt.Errorf("unsupported array declaration for %s", k.Name)
			}
		default:
			return fmt.Errorf("invalid type for %s", k.Name)
		}
		seen[k.Name] = k.Type
	}
	for name := range seen {
		if base := index.ReplaceAllString(name, ""); base != name && seen[base] == "array" {
			return fmt.Errorf("%s collides with indexed members of %s", name, base)
		}
	}
	for _, commands := range [][]Command{s.Jailbox, s.Jailcore} {
		names := map[string]bool{}
		for _, c := range commands {
			if !cliName.MatchString(c.Name) || names[c.Name] || strings.TrimSpace(c.Help) == "" || c.Value != "" && !keyName.MatchString(c.Value) {
				return fmt.Errorf("invalid or duplicate command or missing help for %q", c.Name)
			}
			names[c.Name] = true
		}
	}
	results := map[string]bool{}
	for _, r := range s.Results {
		if !cliName.MatchString(r) || results[r] {
			return fmt.Errorf("invalid or duplicate review result %q", r)
		}
		results[r] = true
	}
	for _, name := range []string{"portal", "status", "config-schema", "connection-info", "review-prepare", "project-check"} {
		if len(s.Outputs[name].Fields) == 0 {
			return fmt.Errorf("missing fields for %s", name)
		}
	}
	for name, o := range s.Outputs {
		switch o.Ignore {
		case Fixed, NewKeys, Optional, Trailing:
		default:
			return fmt.Errorf("invalid reader rule for %s", name)
		}
		fields := map[string]bool{}
		for _, f := range o.Fields {
			if f.Name == "" || f.Type == "" || fields[f.Name] {
				return fmt.Errorf("invalid or duplicate field %q for %s", f.Name, name)
			}
			fields[f.Name] = true
		}
	}
	return nil
}
