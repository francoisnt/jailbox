# 16. Check supported versions early

## Intent

Start after plan 15 and complete this plan before v0.6.0. Tell users about an unsupported Podman version before jailbox does any slow or partial work, and about an unsuitable development image before the editor connects.

### Required outcomes

1. Jailbox has a documented minimum Podman version. Commands that create or attach to a sandbox check it before building images, creating networks or starting containers. The error names the installed and required versions. [R1](#r1-podman)
2. Informational, validation, connection-instruction, stop and cleanup commands do not enforce the minimum, so a user with an old Podman can still inspect and remove a sandbox.
3. Before the editor connects, an editor launch warns when the development image's C library is too old for the editor's server. If the library cannot be identified, launch says so briefly. Terminal use is unaffected and launch continues. The [image guide](../docs/image-compatibility.md) states the requirement. [R2](#r2-glibc)
4. The guides separate the features jailbox requires from the versions it has been tested with. This includes the image's SSH server, which needs `SetEnv` from OpenSSH 7.8.

### Acceptance

The runtime gate passes on the declared minimum Podman version, including filtered networking. If the version suggested by the features cannot be tested reasonably, declare the oldest one that can. Release notes state the new minimum. Portable tests cover the refusal, the exempt commands and unreadable version output. A test with a known old image shows the editor warning before the editor connects, and a supported image shows none. An image whose C library cannot be identified still launches.

### Non-goals

Do not add a new test gate, put minimum versions in `versions.env` or let update scripts change them. Broader host coverage and scheduled tests with the newest Podman remain in the backlog.

## Implementation detail

Derive the Podman candidate from the features jailbox uses and confirm each against Podman's release notes. The current candidate is 4.0, for a fixed address given with `--network name:ip=ADDRESS`. That attribution is unverified.

The editors need glibc 2.28 or newer, except where they support musl, as VSCodium does on Alpine. Recheck the requirement against the pinned editors. The frontend owns the warning and gets the image information through core's public interface.

### Design rationale

#### R1. Podman

Only filtered networking is known to need Podman 4.0. An older version could therefore work until a user turns filtering on, then fail after building images with an error that does not mention the version. Refusing early is clearer, but excludes users whose unfiltered setup might work.

#### R2. glibc

Launch succeeds with an old image and then the editor's own setup fails without mentioning the cause. A warning is enough because the terminal still works.
