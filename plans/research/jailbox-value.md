# Why use jailbox?

A reference for introductions, demonstrations and documentation. Pick the problem the reader already has. Show one workflow that solves it, then explain the limits that matter for that workflow.

See [how the four pillars compare across tools](jailbox-tradeoffs.md), including what happens to everyday Git, CI, editor and recovery workflows.

## The short version

**Give each project its own development environment. Give your agent room to work within limits you choose.**

### Four reasons to use jailbox

Each addresses a problem that exists **before jailbox is introduced**.

Apply the same test to any proposed fifth reason. If a feature preserves something developers already have on the host, explain how it makes isolation practical. Persistent homes, for example, let developers keep their preferences when a container is replaced.

1. **Standardize the project without standardizing everyone's laptop.** Put the compiler, runtime and build tools in the project image. Contributors and agents can use the same toolchain without installing it on each host. Developers keep their personal settings in their own persistent homes.
2. **Let the agent work without handing over your computer.** Give it broad freedom to run commands, install project dependencies and experiment as the sandbox user. In the default Git workflow it works in a separate clone while you continue editing. A failed experiment can damage sandbox work, but the original checkout is not mounted. The container shares the host kernel on Linux, so isolation reduces risk without eliminating it.
3. **Decide which changes you will accept.** Give the agent the context of the whole repository while restricting what it can send back through the Git relay. For example, let it fix a parser while keeping changes to the tests out of the submitted commits. The host checks the paths independently of the agent's instructions.
4. **Choose which internet destinations the sandbox can reach.** A dependency installer may need the package registry. Its install scripts rarely need arbitrary internet access. The optional outbound allowlist lets you make that distinction for the whole sandbox.

### When the outbound allowlist helps

Suppose an agent runs `npm install` and a dependency's install script tries to upload environment variables to an unrelated server. If the registry is allowed and the upload destination is not, the registry download can succeed while the upload fails. The same rule applies to commands suggested by an agent, telemetry sent by a tool and unexpected downloads during a build.

Filtering controls destinations. It cannot tell a legitimate request from a data leak to an allowed service. If you allow a hosted AI provider, the agent can still send it source code. HTTPS content stays encrypted, and Git transfers through the host relay use separate network permissions. For sensitive projects, look at what each allowed service can receive and keep unnecessary secrets out of the sandbox. See the [network settings](../../README.md#choose-what-the-sandbox-can-access) and [security limits](../../docs/security.md).

## The design principle behind all four pillars

**Build on existing developer conventions. Introduce a new abstraction only when it solves a problem those conventions cannot adequately solve.**

The Containerfile defines tools and dependencies. Git manages commits, branches and merges. SSH provides access. Developers keep their own preferences. Jailbox starts and stops the environment, isolates it and enforces the host's policies. The relay earns its complexity by letting the host check proposed transfers without handing its Git credentials to the sandbox.

### One Containerfile. Development, testing and production.

Suppose a Python service already installs its dependencies from a requirements file. Share that step across stages and add the test tools only where needed.

```dockerfile
FROM docker.io/library/python:3.13-slim AS base
COPY requirements.txt /tmp/requirements.txt
RUN python -m pip install --no-cache-dir -r /tmp/requirements.txt

FROM base AS dev
RUN python -m pip install --no-cache-dir pytest

FROM dev AS test
WORKDIR /app
COPY . .
RUN python -m pytest

FROM base AS production
WORKDIR /app
COPY app.py .
CMD ["python", "app.py"]
```

Set `DEV_TARGET_STAGE=dev` in `jailbox.conf`. Jailbox wraps that stage with SSH and opens the project there. CI can run `podman build --target test .` and build the final image separately with `podman build -t localhost/my-app .`. All three paths share the base and application dependency instructions. The production stage leaves out pytest and the jailbox wrapper.

The team can keep building and testing from this file if it stops using jailbox. A developer needs to know which stage to select, without learning a second way to install dependencies. See the [image guide](../../docs/image-compatibility.md) for compatibility requirements.

## Choose an opening

| When someone says… | Lead with… | Show them… |
|---|---|---|
| “I'm halfway through something.” | **Keep working while your agent works.** | A fix on a separate branch while the original unfinished edit stays put. |
| “I keep copying CI failures back into chat.” | **Let the agent check its own work.** | A failed job, the agent reading its log, a corrective commit and a passing rerun. |
| “I asked for one file and got a rewrite.” | **Put the scope of the task in the repo.** | An allowed change and a refused change under the same path rules. |
| “I don't want to hand over my Git keys.” | **Use host Git access without copying host credentials into the sandbox.** | A fetch through the relay and a refused upstream push in the default mode. |
| “I trust my agent. I still want to review its work.” | **Delegate the task and keep the merge decision.** | Inspect a commit, approve a protected change and leave integration for later. |
| “Every project needs different tools.” | **A development environment for every project.** | Two projects using different toolchains with their own caches and preferences. |
| “I haven't touched this project in months.” | **Pick up where you left off.** | Stop, resume and find the same sandbox work and persistent home. |
| “I want to try a risky refactor.” | **Experiment in a separate clone.** | Compare two approaches and bring back only the work worth keeping. |
| “Onboarding means a long setup guide.” | **The project supplies the tools. You keep your preferences.** | A contributor using the project's existing image from a fresh checkout. |
| “We already have an automation system.” | **Give the workflow a development environment it can control.** | A script using [jailcore](../../docs/automation.md) to launch, inspect, run and stop a sandbox. |

## The origin story

Jailbox started with a practical problem. A coding agent needed enough independence to finish a task while its developer kept working. For jailbox itself, finishing meant running tests that create and inspect real Podman containers. The development sandbox had no Podman engine or host engine socket. Local checks could catch many mistakes, but they couldn't verify those behaviors.

The Git relay grew out of the need to let the agent trigger CI without handing it the host's Git credentials. Once the agent could push permitted work, read the failed job's output and try again, the developer could stop carrying error messages between systems. The developer still had a meaningful job when a change needed judgment.

A real example from series 11 ties those ideas together. The agent changed the development image to use ordinary Go environment settings. The relay held the `Containerfile` change for host approval. After approval, the agent pushed, investigated CI failures and corrected them. The developer continued planning other work. [The final run passed](https://github.com/francoisnt/jailbox/actions/runs/51515607204).

## A one-file assignment you can verify

> Fix the parser in `src/parser.go`. Run the existing tests. If the tests or dependencies need changing, explain why before expanding the task.

That prompt describes intent. A host-controlled path rule gives the maintainer a separate way to check the scope of the proposed commits. The agent can still read the surrounding code, run tools and use temporary files.

For a Git project, use these settings in a trusted host configuration. This example assumes an ordinary source file and no other declarations that open additional paths. Check the complete effective policy before relying on it.

```ini
GIT_RELAY=hold
WRITABLE_PATHS=src/parser.go
```

A nonempty writable list makes the rest of the project read-only by default. In relay mode the clone's file permissions discourage accidental edits. A process in the clone can still change them or replace files. **The host enforces which changes can come back through the relay.** The agent cannot expand that permission by editing the config in its own clone.

Demonstrate the difference in a disposable project with a clean starting history.

1. Commit a fix touching only the existing parser file. In the sandbox, run `git push jailbox-check HEAD` against the verified relay check destination. Expect the check to pass. The check endpoint publishes nothing.
2. On a separate test branch, include a change to a read-only test file. If a local guard stops it, distinguish that from a relay refusal. With a commit containing the extra change, repeat the check. Expect the relay to identify the prohibited path. Confirm on the host that `git fetch jailbox` withholds that branch.
3. Bring back the permitted branch and inspect the diff. A read-only violation requires correcting the submitted history or deliberately changing the host policy. Host approval alone cannot override it. Use `REVIEW_REQUIRED_PATHS` for paths the agent may change with approval.

This is useful for fixing an implementation against unchanged tests, letting a translator submit one locale, or limiting a documentation task to one guide. The rules apply to paths. They cannot tell whether the fix is correct, whether the agent ran the tests honestly or whether an allowed file contains harmful code. Verify the submitted commit independently.

For a hard restriction on ordinary writes to the original project, direct mounts with `GIT_RELAY=off` use enforced read-only mounts outside permitted paths. That choice exposes the host checkout, permitted writes take effect immediately and Git metadata can be writable. It gives up the separate clone and relay checks. See [path policy](../../docs/path-policy.md) before choosing. Neither mode installs a repository-wide rule on the Git server or binds people working outside jailbox.

## Keep the existing CI workflow

An agent on the host may already be able to push and watch CI without any setup. The relay lets a developer preserve that feedback loop while moving the agent into a separate environment and keeping host Git credentials outside it. The Podman example explains why we built the relay. Cross-platform tests show why the same workflow matters even when the agent can run every local check.

A useful demonstration starts with a check the sandbox genuinely cannot perform. Examples include testing another operating system, installing a release on a clean machine or exercising services unavailable locally.

- **Jailbox** provides the workspace and mediates Git transfers. The default `hold` mode blocks upstream pushes through the relay. An agent-triggered push workflow needs explicit `direct` permission and a destination the host is willing to authorize. The check endpoint alone never triggers upstream CI.
- **The project and CI provider** decide which pushes trigger tests, what jobs may access and which branches are protected. Treat permission to run CI as meaningful access. Protect runners and secrets even when workflow files require review, since tests and build scripts also execute code.
- **The agent or orchestrator** needs its own permitted way to observe jobs and retrieve logs, especially for private repositories. It diagnoses failures, retries and reports the exact commit and results. Jailbox alone does not run that loop.
- **The developer** decides which changes deserve approval and whether to integrate the result. A passing suite is evidence about the checks that ran.

## When a simpler tool is enough

A Git worktree may be enough to keep edits apart when sharing the host environment and Git metadata is fine. An existing development container may already solve toolchain setup. Jailbox is most useful when someone wants both a separate working environment and host control over Git transfers. The extra commit and review steps cost time when the desired workflow is immediate editing of the host's unfinished work.

## Keep the promise precise

- The default Git clone starts from the host commit. Uncommitted edits stay out of that starting tree, but launch settings and image builds can use uncommitted host files. Review launch inputs before trying an unfamiliar project.
- Outbound access is open by default. Relay rules govern requests the relay receives. Credentials available inside the sandbox can enable independent publication. Restricting writes does not make readable code confidential.
- A persistent home keeps personal settings and caches by default for new homes. Put required system tools in the image. Explain what cleanup deletes before describing a workspace as disposable.
- Describe simultaneous independent tasks as a use case for separate workspaces. Keep future orchestration and VM plans distinct from what the released version provides.

For current behavior, check the [quick start](../../README.md#quick-start), [Git workflow](../../docs/development.md#use-git-in-the-sandbox), [image guide](../../docs/image-compatibility.md), [security limits](../../docs/security.md) and [comparison](../../docs/comparison.md).
