package hostinputs

// LaunchCheckEnv carries the digest of the host permission inputs checked by
// jailbox. The frontend sets it for jailcore up, which reads and unsets it
// before loading configuration. It is private and must stay out of public
// configuration and API output.
const LaunchCheckEnv = "_JAILBOX_LAUNCH_CHECK"

// LaunchDigest distinguishes the per-launch check from the relay scope and configuration digest.
type LaunchDigest string

// LaunchInputs lists the host permissions covered by one launch check.
type LaunchInputs struct {
	Project, Workspace              string
	SetupDigest, RelayScope         string
	RelayMode, ProjectConfig, Allow string
}

func (i LaunchInputs) Digest() LaunchDigest {
	return LaunchDigest(Digest(i.Project, i.Workspace, i.SetupDigest, i.RelayScope, i.RelayMode, i.ProjectConfig, i.Allow))
}
