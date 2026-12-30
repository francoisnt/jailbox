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

## Implementation report

Codex gpt-6.3-astra implemented and Claude claude-opus-5-6 reviewed.

- **Result.** `up`, `exec` and `shell` refuse a Podman engine older than 4.9.3, or one whose version cannot be read, before any other Podman work. The server's version counts on remote connections, and Podman's own error is shown. All other commands are exempt, and a new command must state which group it belongs to. Before an editor connects, launch warns about an old, unsupported or unidentified C library and continues. The guides separate required features from tested versions, and the draft release notes state the minimum.
- **Departures.** Podman 4.0 was too low as a candidate. Every sandbox uses `--userns=keep-id:uid=…,gid=…` from Podman 4.3, so R1's claim that only filtered networking needs a newer version does not hold. The editor check shares the existing SSH call for the file-watching limit, so no public interface was added.
- **Editor requirements.** Both pinned servers need glibc 2.28. On x86-64, VSCodium's file watcher also needs 2.30 and its SQLite module 2.29, so it gets a separate warning. On Alpine, VSCodium needs musl 1.2.3, and VS Code is unsupported.
- **Review.** The reviewer raised two findings, both fixed.
  - A failed version query hid Podman's explanation, such as a stopped Podman machine.
  - `podman info` did needless work on every `exec` and could fail for unrelated reasons. `podman version` replaced it.
- **Convergence.** Two rounds. The implementer kept Ubuntu 18.04 for the old-image test instead of the suggested AlmaLinux 8, because it covers the case where the server cannot start. The reviewer agreed.
- **Decisions.** No user answers and no changes waiting for host review. The lead logged these provisional choices.
  - Podman 4.9.3 is the oldest version the runtime gate can reasonably test. This refuses Debian 12's 4.3.1, which has the needed features. Lowering it means changing one constant and the guides. Settle this before v0.6.0.
  - `connection-info` and the review commands skip the version check. `connection-info` still checks readiness.
  - VSCodium on x86-64 warns on glibc 2.28 and 2.29. Settle this before v0.6.0.
  - The old-image test runs only the probe in the old image.
- **Checks and limits.** Dev with every unit and harness suite passed under `0022`, and the changed suites and affected Go packages under `0002`. Real Podman behavior depends on CI. The old-image check runs the probe through `podman exec` in a real Ubuntu 18.04 container with glibc 2.27, while the sandbox uses a supported image and the editor is a recording stub. It does not show that a sandbox can be built from an old image, that the probe works over SSH in one, or how a real editor behaves there.
