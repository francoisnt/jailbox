# How much of an ordinary development workflow can you keep?

**Which boundaries do you get? What still works? What does it cost to get started? What else do you gain?** Compare the same setup across all four tables. See [the reasoning](#start-with-a-task), [the feature comparison](../../docs/comparison.md) or [why use jailbox](jailbox-value.md) for details. The [market comparison](jailbox-market-comparison.md) looks at why someone might switch or stay with their current tool.

✅ Built in · ⚙️ Needs setup or another layer · ◐ Partial · ❌ Absent in this setup · **?** Unverified

### 1. The four pillars at a glance

| Setup | Standard tools | Host isolation | Project path rules | Network allowlist |
|---|:---:|:---:|:---:|:---:|
| Host + Git worktree | ❌ | ❌ | ❌ | ❌ |
| VS Code Dev Containers | ✅ | ◐ Mounted folder | ⚙️ Mounts | ⚙️ External |
| DevPod | ✅ | ⚙️ Provider | ⚙️ Mounts | ⚙️ Provider |
| Docker Sandboxes · clone | ✅ | ✅ MicroVM | ◐ Source read-only | ✅ Presets |
| GitHub Codespaces | ✅ | ✅ VM | ⚙️ Server rules | **?** |
| Coder | ✅ | ⚙️ Template | ⚙️ Deployment | ⚙️ Deployment |
| **jailbox · relay** | ✅ | ✅ Container | ✅ Transfer | ✅ Optional |
| **jailbox · direct mount** | ✅ | ◐ Mounted folder | ✅ Writes | ✅ Optional |

**Read the labels as well as the symbols.** Isolation covers processes and the original checkout. A VM has a separate kernel. A worktree alone adds no host restrictions. Project rules concern selected paths. Protecting the entire source mount still leaves edits in a private clone. Server rules can supplement any row.

**Built in means available.** Jailbox networking starts open. Its optional domain filter covers sandbox HTTP(S), excludes host relay traffic and cannot prevent disclosure to allowed destinations. Relay path rules govern what crosses the relay. Direct mounts govern writes to the actual checkout.

### 2. Everyday conveniences you keep

| Setup | Local compute | Desktop editor | Private Git fetch | Push for CI | Resume edits | Run container tests¹ |
|---|:---:|:---:|:---:|:---:|:---:|:---:|
| Host + Git worktree | ✅ | ✅ | ✅ Host | ✅ | ✅ | ⚙️ |
| VS Code Dev Containers | ✅ | ✅ | ✅ Forwarded | ✅ | ✅ | ⚙️ |
| DevPod | ⚙️ | ✅ | ✅ Forwarded | ✅ | ⚙️ | ⚙️ |
| Docker Sandboxes · clone | ✅ | ✅ | ✅ SSH agent | ✅ | ✅ | ✅ |
| GitHub Codespaces | ❌ | ✅ | ✅ Token | ✅ | ✅ | ⚙️ |
| Coder | ⚙️ | ✅ | ⚙️ | ⚙️ | ⚙️ | ⚙️ |
| **jailbox · relay** | ✅ | ✅ | ✅ Via host | ⚙️ Authorize | ✅ | ❌ |
| **jailbox · direct mount** | ✅ | ✅ | ⚙️ | ⚙️ | ✅ | ❌ |

Assume an authorized developer and a remote that runs CI on push. Fetch and push describe the usual credential path. Reading private CI logs needs its own access. Resume means reopening the same workspace after stopping it. Rebuilds and deletion have different effects.

¹ Running tests that need a container engine **available to the workspace**. Jailbox supplies no engine or host socket. See [Docker's private engine](https://docs.docker.com/sandboxes/security/isolation/) and [Codespaces registry and engine setup](https://docs.github.com/en/codespaces/reference/allowing-your-codespace-to-access-a-private-registry).

### 3. Cost, accounts and source code

| Setup | Free to use | No account needed | Open source |
|---|:---:|:---:|:---:|
| Host + Git worktree | ✅ | ✅ | ✅ [GPLv2](https://git-scm.com/about) |
| VS Code Dev Containers | ✅ Extension | ✅ Local | ◐ [Open CLI](https://github.com/devcontainers/cli), [proprietary extension](https://code.visualstudio.com/docs/remote/faq#license-and-privacy) |
| DevPod | ✅ Community | ✅ Local | ✅ [MPL 2.0](https://github.com/loft-sh/devpod) |
| Docker Sandboxes · clone | ✅ [Local compute](https://docs.docker.com/sandboxes/faq/) | ❌ [Docker sign-in](https://docs.docker.com/sandboxes-cli/install/) | ❌ [Proprietary](https://github.com/docker/sbx-releases#license) |
| GitHub Codespaces | ◐ [Personal quota](https://docs.github.com/en/billing/concepts/product-billing/github-codespaces) | ❌ GitHub | ❌ Hosted service |
| Coder | ✅ [Community](https://coder.com/pricing) | ❌ [Self-hosted login](https://coder.com/docs/get-started) | ◐ [AGPL core](https://github.com/coder/coder/blob/main/LICENSE) |
| **jailbox · relay** | ✅ | ✅ | ✅ [MIT](../../LICENSE) |
| **jailbox · direct mount** | ✅ | ✅ | ✅ [MIT](../../LICENSE) |

Use a local project as the starting point. An account means a workspace login, including one you administer yourself. Coder can avoid a vendor account while still requiring a local user. The prices and licenses cover the named tooling. Infrastructure, container runtimes, optional editors, private Git remotes and AI providers can have separate costs, accounts and licenses.

**Historical entry.** [Ona announced the shutdown of Ona Cloud](https://ona.com/stories/ona-core-shutdown) for October 31, 2026. The earlier feature comparison includes it. These tables omit the discontinued cloud offering.

### 4. Other reasons to choose each setup

| Setup | Especially useful when you want… | Main tradeoff |
|---|---|---|
| Host + Git worktree | Another branch immediately, with your existing tools | Shared host and Git metadata |
| VS Code Dev Containers | [Integrated debugging and code navigation](https://code.visualstudio.com/docs/devcontainers/containers) in the project environment | Usual local setup edits host files |
| DevPod | [Switch providers or IDEs](https://devpod.sh/docs/what-is-devpod) while keeping the project definition | Infrastructure behavior varies |
| Docker Sandboxes · clone | A [private Docker daemon](https://docs.docker.com/sandboxes/architecture/) for local integration tests | VM storage and separate image cache |
| GitHub Codespaces | [Browser development and settings sync](https://docs.github.com/en/codespaces/about-codespaces/what-are-codespaces) from another computer | Hosted compute and connectivity |
| Coder | [Team templates](https://coder.com/docs/admin/templates) and [browser or SSH access](https://coder.com/docs/user-guides/workspace-access) on chosen infrastructure | Platform administration |
| **jailbox · relay** | Host Git access without forwarding a signing agent, plus a [scriptable local CLI](../../docs/automation.md) | Commit and hand work back explicitly |
| **jailbox · direct mount** | Edit unfinished host work with the project's toolchain | Allowed edits affect the host immediately |

## What happens by default?

**Supporting a workflow and designing a product around it are different choices.** The symbols above summarize capability. For a particular task, also ask how the developer gets there.

| Route | Example | What the developer supplies |
|---|---|---|
| Default | A Git project starts in a separate clone with jailbox's relay in hold mode | No policy change |
| Documented workflow | Use a development stage from the project's Containerfile | Select the stage in jailbox. In [DevPod](https://devpod.sh/docs/developing-in-workspaces/devcontainer-json), point the Dev Container configuration at a Dockerfile. Features are optional |
| Additional configuration | Limit jailbox HTTP(S) destinations | Set and maintain the project's allowlist |
| External infrastructure | Enforce a rule for every push from every client | Configure the Git server independently of the workspace |
| Unsupported in this setup | Run Docker Compose against a private engine supplied by jailbox | Choose another environment for that check |

“Unverified” remains separate from “unsupported.” A documented option can still be hard to discover. Compare the first instructions a newcomer sees as well as the final configuration.

## Start with a task

You have unfinished edits. An agent needs to fix a parser, fetch a private dependency, run tests and submit a commit. You want the implementation changed, the tests left intact and internet access limited to approved services. Tomorrow you want to reopen the project with your editor, Git history, preferences and unfinished work available.

On a familiar host, Git and CI may already work perfectly. The reason to switch is a boundary you need. The reason to stay is how little of that working setup you have to reconstruct.

## The four pillars

Read each row as one setup. The two jailbox modes deliberately occupy separate rows. A writable private clone and enforced read-only mounts on the original checkout offer different protections.

| Setup | Standardize project tools | Isolate work from the host | Control project changes | Control outbound traffic |
|---|---|---|---|---|
| Host with a [Git worktree](https://git-scm.com/docs/git-worktree) | Bring your own toolchain management | Separate working files, shared host and Git repository | Ordinary host permissions and any server rules | Host network policy |
| [VS Code Dev Containers](https://code.visualstudio.com/docs/devcontainers/containers), local folder | Project image and development configuration | Container processes, usually a writable host folder | Configure [mounts](https://docs.docker.com/engine/storage/bind-mounts/) to restrict writes, or clone into a volume for separate files | Configure the engine or proxy. [Disconnecting networking](https://docs.docker.com/engine/network/drivers/none/) also loses ordinary downloads |
| [DevPod](https://devpod.sh/docs/what-is-devpod) | Dev Container configuration across providers | Local or remote, depends on provider and mounts | Configure workspace mounts and repository rules | Provider or workspace network configuration |
| [Docker Sandboxes](https://docs.docker.com/sandboxes/architecture/), local clone mode | [Custom images](https://docs.docker.com/ai/sandboxes/customize/author/base-images/) and agent kits | Separate kernel and Docker daemon in a microVM. Host repository mounted read-only | [Private clone and host fetch](https://docs.docker.com/sandboxes-cli/workflows/git/). Review what to bring back. No equivalent per-path fetch check verified | [Network presets and rules](https://docs.docker.com/ai/sandboxes/governance/access-controls/local/). Check kit allowances too |
| [GitHub Codespaces](https://docs.github.com/en/codespaces/about-codespaces/what-are-codespaces) | Repository Dev Container configuration | Dedicated hosted VM and remote copy | [Scoped token](https://docs.github.com/en/codespaces/reference/security-in-github-codespaces) and separately configured GitHub repository rules | Outbound internet allowed by default |
| [Coder](https://coder.com/docs/admin/templates) | Infrastructure and tools defined by templates | Container or VM chosen by operator | Depends on template, credentials and repository controls | Operator designs the workspace network |
| **jailbox with relay** (default Git workflow) | Compatible project image plus jailbox SSH setup | Restricted local container, separate clone, original checkout unmounted | Advisory local permissions. Host checks changed paths on relay transfers and can require approval | Open by default. Optional HTTP(S) domain allowlist for the sandbox. Host Git transfers are separate |
| **jailbox with direct mount** | Same project image | Same container restrictions, original checkout exposed | Enforced read-only mounts outside configured writable paths. Allowed writes are immediate. Git metadata can be writable | Same optional domain filter. No host Git relay |

These are documented workflows, not a comparative security audit. Deployment-specific controls can change the result. “Unverified” means the cited material did not establish an equivalent control. The jailbox rows describe the [series 11 implementation](../../docs/security.md). Check the installed release before using this in public comparisons.

## What happens to the things that already work?

| Setup | What stays convenient | What changes or needs work |
|---|---|---|
| Host and worktree | Existing Git identity, credentials, CI tools, editor and services are immediately available | Shared processes, tools and credentials remain accessible under the same host account. A separate directory alone cannot contain a command |
| Dev Containers or DevPod | Familiar project setup and editor experience. [VS Code](https://code.visualstudio.com/remote/advancedcontainers/sharing-git-credentials) and [DevPod](https://devpod.sh/docs/developing-in-workspaces/credentials) can reuse credential helpers and forward an SSH agent | If you want to withhold those capabilities, arrange another way to fetch and push. Decide which files, caches and personal settings survive rebuilding |
| Docker Sandboxes | Run Docker-based integration tests inside the VM. Keep a private working copy and [fetch a branch back](https://docs.docker.com/sandboxes-cli/workflows/git/) | Maintain VM state and its own image cache. A read-only source mount still exposes files for reading. Decide how to review paths and authorize upstream pushes |
| Codespaces | Open a configured environment from another machine. GitHub supplies a repository token | Work happens on hosted infrastructure. Check token scope, secrets, connectivity and what survives [rebuild or deletion](https://docs.github.com/en/codespaces/about-codespaces/what-are-codespaces) |
| Coder | Teams can centralize setup and supply ready-to-use environments | Someone operates or buys the platform and configures identity, persistence and networking. This may be the simpler choice for a team that already has it |
| jailbox with relay | Keep editing locally, use normal branches and commits in the clone, fetch through host Git, reconnect over SSH and resume work | Commit to hand work back. Configure Git identity in the sandbox. Authorize upstream pushes separately. No host engine socket. Local Podman and a compatible image are required |
| jailbox with direct mount | Start with unfinished host edits and see allowed changes immediately | Give up independent work and relay review. Arrange sandbox Git authentication if needed. Check that build tools can write to the selected paths |

## Three comparisons worth demonstrating

### Can the agent change the tests to make the build pass?

Ask for a parser fix with [one writable path](jailbox-value.md#a-one-file-assignment-you-can-verify). A worktree keeps edits separate. A read-only mount can prevent writes to the mounted tests. A private clone lets the developer inspect a result. The jailbox relay checks whether the submitted history is eligible to cross back even if local file permissions were changed. A test run inside that clone can still reflect local edits. Run trusted checks against the actual submitted commit.

For a policy that should apply to everyone pushing to the repository, consider [GitHub push rulesets](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets) where available. [Required code-owner review](https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/customizing-your-repository/about-code-owners) can govern merging. Those controls can complement jailbox. A relay rule applies only to transfers through that relay.

### Can the agent keep using Git and CI?

On the host, a push may already trigger CI without any setup. In jailbox, the default relay lets the agent fetch through the host while leaving upstream publication to the developer. To let the agent trigger push-based CI, authorize the destination and use direct relay pushes with `GIT_RELAY=direct`. This still uses a separate clone. It is distinct from `GIT_RELAY=off`, which mounts the host checkout.

The host keeps its Git credentials. The agent still needs separate access to private CI results. Protect runners and secrets independently. If running container tests locally is essential, Docker Sandboxes' private daemon may be a better fit. See [the CI workflow](jailbox-value.md#keep-the-existing-ci-workflow).

### What will still be there tomorrow?

Stop the workspace with an uncommitted edit, an unpublished commit and a personal tool setting. Resume it, then check what happens when the underlying image is rebuilt. Distinguish those steps from deleting the workspace. In jailbox the relay clone and a persistent home let ordinary work survive container replacement. System tools belong in the image. New homes persist by default, existing homes keep their policy and full cleanup deletes the clone. See [development and recovery](../../docs/development.md).

## The tradeoff in one paragraph

Choose jailbox when you want project tools off your laptop, an independent working copy, host control over which changes come back and the option to limit internet destinations. You can still use your editor, commit with Git, fetch private project history through the host and resume unfinished work. You pay for those boundaries with image setup, a separate checkout and an explicit handoff. If all you need is another branch to work on, start with a worktree.
