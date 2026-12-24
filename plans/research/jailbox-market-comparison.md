# Where jailbox fits among development tools

**The strongest case for jailbox is a developer who wants to delegate a substantial task on their own computer and decide which changes come back.** They already have an editor, Git credentials and working CI. They want the agent to keep using that workflow without giving it the same access they have.

This is a positioning hypothesis based on documented workflows, checked December 24, 2026. It describes the series 11 implementation. It does not measure demand, market share or comparative security. See [why use jailbox](jailbox-value.md) for messaging and the [tradeoff tables](jailbox-tradeoffs.md) for the four pillars, everyday conveniences, cost, accounts and licensing.

## What would make someone switch?

| Starting point | Why stay there? | When jailbox earns a look |
|---|---|---|
| Agent on the host | Existing credentials, tools and CI already work. No extra setup. | The developer wants to grant broad command access without exposing the same host files and credentials. |
| [Git worktrees](https://git-scm.com/docs/git-worktree) | A second checkout solves overlapping edits with very little overhead. | Separate files still leave the same host account, toolchain and shared Git metadata. |
| [VS Code Dev Containers](https://code.visualstudio.com/docs/devcontainers/create-dev-container) | The team already has a working development environment, possibly with Compose services. | The team wants an independent clone and host checks on submitted paths, and can reuse its development image. |
| [Docker Sandboxes](https://docs.docker.com/sandboxes/architecture/) | A local microVM can run Docker builds and container tests in its own engine. | The developer values an open-source, account-free local tool and wants host-enforced path checks on Git transfers. |
| [DevPod](https://devpod.sh/docs/what-is-devpod) | The same project definition works across providers and editors. | Local Podman is sufficient and the priority is controlling what the agent can send back through Git. |
| [GitHub Codespaces](https://docs.github.com/en/codespaces/about-codespaces/what-are-codespaces) | A browser and a GitHub account can be enough to start work on hosted compute. | The developer wants to run on their own hardware without a workspace service or usage quota. |
| [Coder](https://coder.com/docs/admin/templates) | A platform team can provide environments on infrastructure it controls. | An individual or small team wants to start locally without operating a workspace platform. |

## Why jailbox started and why someone might choose it today

The maintainer remembers looking for a way to edit a Containerfile and work directly from it. DevPod's emphasis on `devcontainer.json` and reusable Features made that route hard to spot. Discovering the Dockerfile option earlier might have been enough to avoid starting jailbox. That experience explains one developer's choice. It does not establish how others experience DevPod.

The reason to choose jailbox today goes further. Running agents independently led to a need for CI access, host-controlled Git transfers and review of sensitive paths. Compare what happens when an agent submits a change outside its assignment, as well as how each tool starts the workspace.

## Three comparisons to get right

### DevPod and jailbox start from different questions

**DevPod asks where the workspace should run.** Its [providers and editor support](https://devpod.sh/docs/what-is-devpod) let a team carry a project definition between a laptop and remote infrastructure. For a developer changing machines or IDEs, this flexibility may matter more than local policy.

**Jailbox asks what the workspace may do.** It starts from a compatible image or build file and leaves dependency installation there. A team already building a production image can select a [development stage](jailbox-value.md#one-containerfile-development-testing-and-production) in the same file. [DevPod also supports Dockerfiles](https://devpod.sh/docs/developing-in-workspaces/devcontainer-json), Features are optional and DevPod can infer defaults when configuration is absent. The distinction is which route developers encounter first.

**Try fetching a private repository, then submitting a protected change.** DevPod's [automatic credential sharing](https://devpod.sh/docs/developing-in-workspaces/credentials) makes the first step convenient through a Git credential helper or SSH agent forwarding. Developers can turn off sharing and arrange access separately. Jailbox instead lets the host perform permitted Git operations and check changed paths before transfer. Its default relay refuses upstream pushes. The DevPod documentation reviewed here does not establish an equivalent per-path transfer check.

Choose DevPod for provider portability and familiar Dev Container tooling. Consider jailbox when keeping the existing build file central and controlling delegated Git access are worth a separate handoff.

### Docker Sandboxes competes on what an agent can do

Both products can give an agent a [private clone and a Git handoff](https://docs.docker.com/sandboxes-cli/workflows/git/). Both offer network controls. Docker's [local compute is free](https://docs.docker.com/sandboxes/faq/), so price alone is a weak distinction. Docker requires [sign-in](https://docs.docker.com/sandboxes-cli/install/) and distributes a [proprietary runtime](https://github.com/docker/sbx-releases#license). Jailbox uses the [MIT license](../../LICENSE) and needs no jailbox account.

**Where Docker wins.** If the task is to run a Compose stack or debug a failing Docker build locally, Docker's [private engine and separate kernel](https://docs.docker.com/sandboxes/security/isolation/) are compelling. Jailbox deliberately exposes no host engine socket. Moving a check to CI can preserve independence, but adds a push, a queue and a way to retrieve results.

**Where to demonstrate jailbox.** Give the agent one source file to fix and keep the existing tests outside the permitted path. Show the host withholding a commit that also changes a test. Then bring back a permitted fix and run independent checks. Docker's clone mode protects the original mount from writes. Its cited Git workflow does not establish an equivalent per-path check on host fetch. Avoid claiming exclusivity.

### Dev Containers competes on how easy it is to start

[Dev Containers](https://code.visualstudio.com/docs/devcontainers/containers) brings development tools, debugging and editor integration together. Its [credential sharing](https://code.visualstudio.com/remote/advancedcontainers/sharing-git-credentials) helps Git work immediately. A team with a good setup already gets much of the standardization benefit.

**Where Dev Containers wins.** An application with a working Compose definition for a database, cache and application server can reuse it. Jailbox can reuse a compatible image but does not orchestrate that stack or interpret the entire Dev Container definition. Starting again with a second configuration costs real effort.

**Where to demonstrate jailbox.** Use the same project image and leave an unfinished host edit visible. Fix a failing test in a separate clone, fetch private history through the host and review the result without forwarding an SSH agent. Show the extra configuration and commit step. If the team only needs consistent tools and immediate edits to its checkout, staying with Dev Containers is reasonable.

## Other advantages worth learning from

| A job developers want done | Existing example | What jailbox would have to address |
|---|---|---|
| Understand a blocked download | [Docker network logs](https://docs.docker.com/sandboxes/network-access/) | Help distinguish a denied destination from DNS, authentication or tool configuration failures. Avoid exposing sensitive request data. |
| Use a service without placing its long-lived token in the workspace | [Docker credential substitution](https://docs.docker.com/sandboxes/architecture/) | The Git relay covers specific Git operations. General service access would need controls over what a credential can authorize. |
| Keep a task running when the laptop closes | [DevPod providers](https://devpod.sh/docs/what-is-devpod) and [remote Coder workspaces](https://coder.com/docs/user-guides/workspace-access) | Local persistence preserves work between sessions. Continuing execution requires another running machine. |
| Reduce first launch time | [Codespaces prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/about-github-codespaces-prebuilds) | Try a prebuilt project image and existing caches before considering workspace prebuild infrastructure. |
| Show a running application to someone else | [Codespaces forwarded URLs](https://docs.github.com/en/codespaces/developing-in-a-codespace/forwarding-ports-in-your-codespace) | Personal SSH access and publishing an application to others involve different authorization decisions. |
| Use a preferred workstation or IDE | [Docker on Windows](https://docs.docker.com/sandboxes-cli/install/), [Coder with JetBrains](https://coder.com/docs/user-guides/workspace-access) | Jailbox integrates VS Code and VSCodium. SSH offers other clients a starting point. Native Windows support and verified Mac runtime coverage are separate gaps. |
| Stop idle infrastructure automatically | [DevPod inactivity timeouts](https://devpod.sh/docs/developing-in-workspaces/inactivity-timeout) | An unattended agent may still be working after the terminal disconnects. Stopping it can interrupt useful work. |

## What to investigate first

These are recommendations for evaluating product gaps. They do not authorize implementation.

1. **Try an existing project unchanged.** Start with its development image and an ordinary contributor task. Identify precisely where duplicate setup begins. Distinguish a missing tool from a missing service and an unsupported workflow.
2. **Diagnose a blocked download.** With filtering enabled, follow the current failure message from the terminal to a working configuration. See whether the developer can identify the required destination without opening general internet access.
3. **Run a container-dependent task.** Compare what a private engine can verify locally with what the project's CI can verify after a push. Include the wait, credentials and manual steps. Use that evidence when considering VM support.
4. **Keep platform work separate.** Remote compute, shared previews, generalized credential handling and team administration each introduce lasting operational or security responsibilities. First check whether an existing service or the planned orchestrator can own them.

## Claims to keep precise

- A project image standardizes tools. Personal settings, mutable dependencies and external services can still change results.
- Local isolation and path policy solve different problems. A separate kernel can provide stronger process isolation while a relay can enforce narrower Git transfers. Neither property implies the other.
- In jailbox's default Git workflow, local file permissions are advisory. The [relay checks submitted paths](../../docs/path-policy.md#publication). Direct mounts put enforced restrictions on host files but expose the original checkout. Server rules remain useful for pushes outside the relay.
- The [optional network filter](../../docs/security.md#network-enforcement) limits destinations. Allowed services can receive data, and the relay uses host networking. CI job access and runner permissions need their own controls.
- A local, account-free workspace can still use paid agents, private remotes and other authenticated services. Verify platform and release claims against the [published package](../../README.md#quick-start) before promotion.
