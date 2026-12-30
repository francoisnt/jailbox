# What jailbox asks of a development image

Research note · 15 December 2026 · checkout `9791238`

**The biggest opportunity is keeping installed tools usable after login.** A tool can be present in the image yet disappear from the search path, belong to a different user, or fail on its first download. Those failures have different causes. Restoring the original user alone would still leave two of them.

This survey follows an image from selection through build, startup, daily use and reuse. It covers the current Linux container contract, including optional editor, relay, forwarding and filtered network modes. It separates requirements that block launch from differences users discover later. It makes no implementation decisions.

## Where a change would help

Read up for greater user value and right for greater difficulty. Each entry links to the decision behind the restriction. Entries sharing a cell are tied.

| User value ↑  /  Difficulty → | Easier | Moderate | Harder |
|---|---|---|---|
| **High** | — | [A Session environment](#a-session-environment) | [B Managed account](#b-managed-account) · [C Writable caches](#c-writable-caches) |
| **Medium** | [D Image volumes](#d-image-volumes) | [E Build arguments](#e-build-arguments) · [F Image refresh](#f-image-refresh) · [G Editor packages](#g-editor-packages) | [H Build credentials](#h-build-credentials) · [I Distribution packages](#i-distribution-packages) · [J Startup](#j-startup) · [K Workspace path](#k-workspace-path) · [L Home contents](#l-home-contents) |
| **Lower** | [M Inherited settings](#m-inherited-settings) · [N Resource budgets](#n-resource-budgets) | [O Shell probes](#o-shell-probes) · [P CPU targets](#p-cpu-targets) · [Q Build paths](#q-build-paths) | [R SSH server](#r-ssh-server) · [S Wrapper layout](#s-wrapper-layout) · [T Git integration](#t-git-integration) |

**How to read these estimates.** Each position rates the specific relief described below, including testing and migration. Easier means a local change with an existing mechanism. Moderate means several consumers or modes must agree. Harder means new trust decisions, persistent state, lifecycle changes or ongoing platform support. High value means broad daily toolchain impact with a costly workaround. Medium means a serious blocker for a subset or a usable workaround. Lower means narrower impact, partial relief or existing controls. A lower rating can still mean complete failure for an affected team.

These are engineering judgments, with no usage sample or timing measurements. In particular, the reach of volume declarations, private builds and unsupported distributions is uncertain. Teams dependent on private packages would move H up. A team using only prebuilt images gains little from E or H. Benefits overlap and should not be added together. Security guarantees with no permissible removal sit outside the graph.

## Which decisions belong together

| Design choice | Expectations it creates | Why separate the changes |
|---|---|---|
| Use SSH for all development sessions | A session settings, R server features, G editor dependencies | Session variables can survive without changing the transport. Editor dependencies can fail even when SSH works. |
| Give the sandbox its own identity and storage | B account, L home contents, K workspace path, T Git integration | The user name, numeric ownership, retained files and location of the checkout can change independently. |
| Control writes and resource use | C tool caches, D image volumes, N budgets | A missing writable directory, an unexpected mount and a full temporary disk need different remedies. |
| Build from explicit host inputs and reuse existing containers | Q trusted paths, E build parameters, H credentials, F refresh | Picking a file, passing data, granting access and deciding when to rebuild have different trust and lifecycle costs. |
| Install jailbox into the project image | S layout, O probes, I packages, P compiled helpers | A package manager change cannot fix an incompatible build trigger, missing shell or unsupported CPU. |
| Start SSH as the container's main process | J entrypoint and services, M inherited settings | Clearing a command does not clear all assumptions about the process that runs. |

## Why the expectations exist

Each entry gives the symptom, the reason for the choice, and the specific change being rated. **Inferred** marks a rationale reconstructed from the implementation where the history did not explain the original decision. Commit IDs identify local evidence, including decisions that have since changed.

### A. Session environment

- **Expectation.** Tools must be discoverable and configured after SSH creates a fresh session. Image `PATH`, `JAVA_HOME`, virtual environment settings, locale and language tool variables do not reliably survive. With host forwarding, jailbox passes a restricted `PATH` and restores the command prefix on login. A distribution profile can still reset the rest. An unsupported path can prevent startup in this mode.
- **Why.** SSH provides the same authenticated route for terminals, remote commands, home setup and editors. Server-side proxy settings were added after clients lost them (`92e5b0c`). General environment loss is a side effect. Jailbox's own [development image](../../Containerfile) links Go into the default path and edits Go defaults to compensate (`40ca951`).
- **Relief.** Preserve usable image settings across session types. This reaches many tools without changing accounts. Distinguish declared values from builder inputs and credentials, preserve SSH, proxy, forwarding and Git identity rules, and handle login profiles and quoting. A restored cache path can expose C.

### B. Managed account

- **Expectation.** Image `USER`, group memberships, private homes and user-specific startup files cannot be relied on. Shared, executable tools can work anywhere. Global installation is a workaround. The image must permit creating a new `jailbox` user and group, with readable account databases, compatible account tools, a usable login shell, key login and one free numeric ID for both. The preferred positive ID can be below 1000. Fallback searches 1000–60000.
- **Why.** Configurable usernames once existed (`f40101f`). Simplification replaced them with one account (`1756a55`). Later, mapping the host identity to unused IDs preserved existing users and host ownership even when another account already had the host ID (`294a520`). The fixed name also simplifies SSH, mounts and validation **(inferred)**. Host ownership does not require that particular name.
- **Relief.** Make tools owned by a compatible non-root image user usable. Reusing an account must address its groups, shell, home, existing files, numeric mapping and identity checks across rebuilds. It cannot solve root-only tools. Merely picking another unused name solves the rarer collision at lower effort.

### C. Writable caches

- **Expectation.** Runtime installs and downloads must fit writable storage. A tool may start successfully and then fail when writing to `/go`, `/usr/local/cargo` or a global package directory. Even a path writable by its owner in the original image can sit on a read-only filesystem here.
- **Why.** The [security model](../../docs/security.md#what-jailbox-does-well) protects system files and installed helpers against changes during the session. A disposable writable container layer would still allow changes during that session. The home, permitted project paths and temporary mounts serve different purposes.
- **Relief.** Give tools writable cache and download locations while keeping installed binaries and configuration intact. Moving one known cache is easy. General support is hard because a single directory can contain both tools and state, a mount can hide the tools, and retained data can outlive a toolchain. Test actual installs after A.

### D. Image volumes

- **Expectation.** An inherited `VOLUME` can add a mount the user never requested. [Podman normally creates an anonymous volume](https://docs.podman.io/en/latest/markdown/podman-run.1.html). Jailbox [rejects unrecognized destinations](../../cmd/jailcore/internal/compatibility/container.go) when checking the container. A declaration alone can therefore cause a mismatch.
- **Why.** Explicit mount checks let jailbox verify the storage and protections it agreed to use (`f9f0618`). There is no evidence that rejecting images with incidental volume metadata was a goal.
- **Relief.** Suppress incidental image mounts using Podman's existing ignore option and check creation, probes and reuse. This is the easy case. Images needing the storage itself still face C or L. Do not accept arbitrary extra mounts.

### E. Build arguments

- **Expectation.** The project must build with a file, context and optional target stage. Arguments without usable defaults, additional contexts, custom build options and orchestration supplied only by Compose or Dev Container settings are absent. A separately built `DEV_IMAGE` skips this step.
- **Why.** The [build command](../../cmd/jailcore/internal/resources/images.go) is assembled from a few data fields. A small set keeps inputs predictable across configuration, validation and reuse **(inferred)**. No evidence suggests ordinary parameterized builds were deliberately excluded.
- **Relief.** Support ordinary non-secret build parameters. Configuration, quoting, changes that require recreation and diagnostics must agree. This score excludes arbitrary command execution, full Compose support and H.

### F. Image refresh

- **Expectation.** Editing a Containerfile or moving an image tag does not replace a running or stopped-but-reusable sandbox. A new build can still use a locally cached tag. Recreating the container and fetching a newer registry image are separate operations.
- **Why.** Existing sessions and state survive ordinary launch. On creation the wrapper uses the resolved local image ID so a retagged local image cannot silently select an older base. See [resource lifetimes](../../ARCHITECTURE.md) and the [refresh idea](../backlog.md#refresh-development-images-automatically).
- **Relief.** Make a fresh image choice reliable at explicit recreation. Registry outages, offline use, pinned references and rollback make automatic refresh more involved than adding a pull. Existing users can refresh the local image and recreate deliberately.

### G. Editor packages

- **Expectation.** Even a headless build installs editor-oriented dependencies such as tar, process tools, runtime libraries and Alpine compatibility packages. A missing package can block a terminal-only user. Actual editor attachment additionally needs a compatible remote server, writable home and bootstrap access. The [tested matrix](../../docs/development.md#tested-configurations) pairs Alpine with VSCodium only.
- **Why.** Bash and Alpine libraries addressed real Remote SSH failures (`f61ed93`, `84578d2`, `36cfdd5`). A common wrapper makes later editor attachment simpler **(inferred)**.
- **Relief.** Separate genuinely editor-only prerequisites from the headless minimum. Identify shared tools first and account for later attachment to an existing container. This cannot make an unsupported upstream editor server work.

### H. Build credentials

- **Expectation.** A build needing a secret mount or SSH agent must arrange that outside jailbox today. Registry access already configured for Podman is a different matter. Runtime forwarding and the egress allowlist do not supply build credentials or protect build inputs.
- **Why.** No credential channel exists in the project build interface. Restricting what a build can receive limits accidental host exposure **(inferred)**. The [build-context warning](../../docs/security.md#important-realities) explains why runtime masks cannot protect secrets copied during a build.
- **Relief.** Enable private dependency builds with narrowly authorized inputs. The challenge is deciding which build receives what, avoiding accidental persistence in logs and caches, and handling changes safely. Prebuilding remains a workable alternative.

### I. Distribution packages

- **Expectation.** The probe and wrapper recognize `apt-get`, `apk`, `dnf` or `yum`. The chosen manager must resolve the expected package names and versions, with working repositories, trust roots and network or local sources as needed. An image with all tools preinstalled still faces the manager check. Minimal Red Hat images with only `microdnf` are one example.
- **Why.** The [installer](../../cmd/jailbox-container/internal/wrapper/setup.go) relies on distro packages to provide SSH, Bash, Git, curl, certificates, utilities and native libraries compatible with the image. Delegating dependency resolution to the distribution avoids maintaining a separate runtime for each base **(inferred)**.
- **Relief.** Remove the need for a recognized working manager when prerequisites can be supplied otherwise. Verifying existing tools or supplying them independently changes version, update and compatibility responsibilities. Adding one package manager is a smaller, narrower change.

### J. Startup

- **Expectation.** The image must work without its `ENTRYPOINT` and `CMD`. No image service, initialization, privilege drop or environment export is guaranteed. A database normally started there needs separate startup and writable state.
- **Why.** This was a real failure. An inherited entrypoint could make a valid image look shell-less during probes or prevent SSH startup. Commit `e288fe7` cleared it and added a [failing entrypoint fixture](../../tests/integration/dev-images.Containerfile).
- **Relief.** Accommodate compatible non-root initialization or services while preserving readiness, failure reporting, shutdown and resume. An entrypoint that ignores the supplied command cannot own SSH startup. Exports alone do not fix A. New-home setup runs only on home creation, so it cannot replace every-start initialization.

### K. Workspace path

- **Expectation.** The project is mounted at `/home/jailbox/project`. An inherited `WORKDIR` can affect container processes but does not relocate that mount or direct SSH sessions there. Scripts expecting `/app` can see unrelated image files.
- **Why.** Configurable `REMOTE_PATH` was removed in `5894cfc`. The commit records no detailed reason. Today one location keeps the shell, editor, relay, forwarding, mount policy and connection information consistent **(inferred)**.
- **Relief.** Support another project location consistently. A simple alias helps some applications but may collide with existing files or resolve to a different physical path. Actual relocation touches every consumer and must preserve protected paths.

### L. Home contents

- **Expectation.** The mounted home has its own lifetime. Image changes under that path cannot be assumed to refresh an existing volume. New-home setup requires an executable script with a usable interpreter and runs after readiness, under sandbox policy. A retained home skips setup even when the script changes.
- **Why.** The [home policy](../../docs/development.md#reproducible-home-setup) keeps user files and installed editor servers across container replacement or supports a reproducible fresh home. Reset deliberately removes the home while preserving sandbox work (`e2ebb91`, `9791238`).
- **Relief.** Keep image-provided home tools or defaults usable across rebuilds. Updating them without overwriting user edits, resurrecting stale settings or breaking ownership requires a policy for conflicts. Reusing the image username alone leaves this problem intact.

### M. Inherited settings

- **Expectation.** Clearing the entrypoint leaves other image metadata to the builder and runtime. A retained `HEALTHCHECK` may test an application that never starts. A custom `STOPSIGNAL` may target the wrong process. `EXPOSE` does not publish application ports to the host. Jailbox publishes SSH on loopback and users can forward application ports.
- **Why.** The [wrapper](../../cmd/jailcore/Containerfile.wrapper) and [launch arguments](../../cmd/jailcore/internal/resources/container.go) specifically establish the SSH command and endpoint. No recorded intent was found for retaining health checks or stop signals. Their effect depends on the image format and [Podman's image defaults](https://github.com/containers/podman/blob/main/pkg/specgen/generate/container.go).
- **Relief.** Make health checks and shutdown predictable for the actual SSH process. Local overrides are relatively straightforward. Reproducing an application's health contract or automatically exposing its ports would be different work.

### N. Resource budgets

- **Expectation.** Builds and services inside the running sandbox share default limits of `4g` memory, 2 CPUs and 256 processes. These are configurable. Temporary storage has separate explicit limits of 512 MiB at `/tmp` and 64 MiB at `/run`. Large extracts can exhaust temporary space even with memory available.
- **Why.** Bounding a workload limits its impact on the host **(inferred)**. The [defaults](../../internal/configapi/) preserve earlier behavior. Temporary storage permits runtime writes without changing the root. Commit `0428115` allowed execution in `/tmp` after native unpacking tools failed.
- **Relief.** Make temporary storage sizing as adaptable as existing resource limits. This is narrow and existing tools can sometimes move temporary work to the home. No evidence establishes the current sizes as universal requirements.

### O. Shell probes

- **Expectation.** The original image must run a shell and expose its manager on the probe user's search path without network or capabilities. The first check accepts `/bin/sh` or Bash. The wrapper later invokes `sh`, and identity lookup and startup require `/bin/sh`. Setup and runtime also assume ordinary Unix utilities, a usable search path for `sshd`, and Bash for session checks. A Bash-only probe success is insufficient.
- **Why.** Probes aim to report unsuitable stages early **(inferred)**. Isolation was added because they execute image code before runtime protections apply (`984ae91`). Scripts then perform setup and verify the live sandbox.
- **Relief.** Remove false refusals caused by the probe user, search path or mismatched tests, and diagnose the real missing prerequisite. Supporting a truly shell-free image would also require I, R and S.

### P. CPU targets

- **Expectation.** The Linux image must be amd64 or arm64 and runnable by the Podman host, natively or with working emulation. A host capable of running some other architecture does not supply the missing jailbox program.
- **Why.** Shipping a compiled, version-matched container helper removed a Python runtime dependency (`40ca951`). The [wrapper build](../../cmd/jailcore/internal/resources/images.go) selects the program by image architecture. The exact two-target cutoff appears to reflect supported builds and tests **(inferred)**.
- **Relief.** Add one viable target across compilation, bundle contents, selection and runtime verification. This helps a specific platform audience. Cross-compilation alone gives no runtime evidence.

### Q. Build paths

- **Expectation.** Use a prebuilt image or a readable regular build file and accessible directory context. Discovery prefers Containerfile then Dockerfile in the root, then the same pair in `.devcontainer`. Explicit paths and stage selection are supported. Symlink components and control characters in selected paths are refused. Launch uses the trusted host checkout, so edits only in the sandbox clone do not select new build inputs.
- **Why.** The selected file is executable build input. Commit `984ae91` addressed an editable custom Containerfile influencing the next build. [Path checks](../../cmd/jailcore/internal/configuration/paths.go) and [project policy](../../docs/path-policy.md) keep the file reviewed or protected in the relevant mode.
- **Relief.** Accommodate common alternate layouts that use links while proving the same trusted file is selected, protected and built. Explicit paths already cover many layouts. Discovery of a Dockerfile does not interpret a devcontainer configuration.

### R. SSH server

- **Expectation.** The wrapper must obtain a working OpenSSH server with `SetEnv` support, key tools and compatible server options. Setup tests the feature, usually available from 7.8, rather than comparing version strings. Startup also needs an unprivileged daemon able to read the mounted keys and write private state in `/run`. A preinstalled server alone does not skip I.
- **Why.** Clients and editors share one authenticated connection mechanism. Server-side delivery reaches editors that ignore client settings. Read-only authentication material prevents sandbox edits from deciding who connects on restart (`7918901`, `3f8671b`).
- **Relief.** Decouple server compatibility from the distro version. Shipping and maintaining another server build or changing how every client receives settings is expensive for the older images helped. A can improve tool availability without replacing SSH.

### S. Wrapper layout

- **Expectation.** The image must work as a base for a second build, including a root setup step. Inherited [ONBUILD instructions](https://docs.docker.com/reference/dockerfile/#onbuild) can expect project files absent from the staged wrapper context. Custom build shells and working directories can affect setup. The image must tolerate writes under `/etc/ssh`, `/etc/profile.d`, `/usr/local/bin` and `/usr/local/lib`, and staging in `/tmp`. Conflicting files may be replaced or rejected, including symlink destinations checked by the installer.
- **Why.** Layering keeps the project toolchain and adds versioned programs without requiring a project-specific jailbox recipe. The [runtime tree installer](../../cmd/jailbox-container/internal/wrapper/setup.go) avoids recursive permission changes to unrelated base files. A separate build context limits what the wrapper needs from the checkout.
- **Relief.** Reduce dependence on inherited build behavior and shared paths. Supplying components outside that layer would change packaging, mount validation, initialization and updates. There is little evidence about how often these particular collisions occur.

### T. Git integration

- **Expectation.** The wrapper installs Git and records its absolute executable path. Relay setup and permission reconciliation use that copy even with host forwarding. Older image Git lacks the optional configured hooks used from Git 2.54 for staged checks and restoring advisory permissions. A generated read-only `.gitconfig` can cover the home file, so tools cannot assume global Git settings are writable there.
- **Why.** The [hook implementation](../../cmd/jailbox-container/internal/relayconfig/hooks.go) helps catch mistakes locally while the host enforces publication. The identity mount at the time of the survey shares selected name and email settings without copying the user's entire Git configuration. The version threshold applies to optional behavior, not general launch.
- **Relief.** Offer comparable feedback on older Git while respecting existing hooks and identity settings. This affects a subset of relay workflows and creates ongoing Git compatibility work. Restoring image Git environment overrides in A could change which identity or configuration Git actually uses.

## Expectations that protect the sandbox

These decisions also restrict images. Removing them would change the security contract, so assigning an engineering difficulty to their removal would be misleading. Related changes that preserve them appear in the graph.

| Decision | What the image or workflow must tolerate | Why it stays |
|---|---|---|
| Unprivileged runtime | No root-only initialization, added Linux capabilities, privilege gain from setuid, privileged devices or host engine socket. Tools requiring a local Docker daemon cannot assume one. | Code in the image should not acquire host control. A root wrapper build grants no such runtime privileges. B and J can only help non-root workloads. |
| Read-only system and verified mounts | No system updates during a session. Keep authentication, policy and managed mounts intact. Runtime checks expect Linux process and mount information under `/proc`, working file metadata tools and correct ownership. | Jailbox verifies actual permissions, process restrictions and storage before relying on them. C and D address legitimate writes and accidental mounts. |
| Controlled project access | Direct mounts can enforce read-only paths and masks. Relay work uses a separate writable clone, where untracked host inputs may be missing. Writes in that clone do not imply permission to publish. | Protect host files and the inputs used on later launches. K and Q must preserve the same policy at any alternate location. |
| Pinned SSH and explicit host access | Key-only access, no SSH agent or X11 forwarding, no remote TCP listeners, no automatic publishing of image ports. Host command forwarding is optional, requires an inactive relay and takes precedence on the command path when enabled. | Avoid giving sandbox code ambient host credentials or services. SSH forwarding of selected ports and explicitly approved commands meet narrower needs. |
| Optional network filtering | With filtering enabled, clients must use the allowed HTTP(S) proxy. No direct external route or external DNS is available. Editor launch adds bootstrap hosts. Headless launch does not. The default network is unrestricted. | Restrict destinations when selected. Tool downloads and home setup must work under that policy. The policy does not govern image builds or host relay traffic. |

See the [security guide](../../docs/security.md), [live checks](../../cmd/jailbox-container/internal/readiness/session.go), [SSH startup](../../cmd/jailbox-container/internal/wrapper/start.go) and [development guide](../../docs/development.md). The reasons for these boundaries are documented. Their exact implementation can evolve.

## What would change the ranking

1. Compare a tool installed in a shared directory with one in a private home. Check discovery, execution and a first dependency download separately. If restoring the environment and relocating one cache solve both cases, B is less valuable than estimated.
2. Try a plain image, an image with an unused volume and one that actually writes to its volume. Inspect mount inventory on creation and reuse. This separates D from C and tests a Podman-dependent prediction.
3. Compare a headless session and real editor attachment on the same minimal base. Record the first missing package or failed operation. This separates G from I and R.
4. Ask affected teams which workaround they use today and how often it recurs. Distinguish a one-time alternative build from repeated failures after every rebuild or login.

## Technical summary

The primary evidence is the [image selection and probe code](../../cmd/jailcore/internal/resources/images.go), [wrapper](../../cmd/jailcore/Containerfile.wrapper), [setup](../../cmd/jailbox-container/internal/wrapper/setup.go), [container launch](../../cmd/jailcore/internal/resources/container.go), [compatibility checks](../../cmd/jailcore/internal/compatibility/container.go) and [runtime fixtures](../../tests/integration/dev-images.Containerfile). Existing fixtures include Debian, Alpine, Fedora, a conflicting numeric ID, a failing entrypoint and a reserved username. These examples establish test intent. This survey used source and history review only. It did not execute images, establish failure rates or test the proposed changes.
