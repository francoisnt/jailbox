# 18. Make jailbox easy to find, understand and use on real projects

## Intent

Run after the preceding active plans, the maintainer's review of 11.6 and publication of the series 11 release. Plan 12 remains deferred. Neither VM support nor the planned orchestrator is a prerequisite.

Help developers give an agent a real task while they keep working in their own checkout. Make jailbox easy to try and useful in everyday work. Developers should be able to predict what a command will do, see what happened and know what to do next without learning how jailbox works internally. Put the example where developers already look for tools like jailbox.

Prefer improvements that stay useful with little upkeep. Reuse existing guides, examples and release checks. Identify the benefit and ongoing work before taking on another distribution channel or integration. [R4](#r4-maintenance)

### Acceptance

1. From a clean installation, a developer can follow one short written example through a passing test and a reviewed commit. No editor, paid agent or project of their own is required. [R1](#r1-first-session)
2. Verify the workflow on an existing project with its own tools. Fix avoidable setup steps, confusing instructions and misleading diagnostics found along the way. Repeat the affected steps and document any remaining workarounds. Preserve permission prompts and security defaults. [R2](#r2-everyday-use)
3. Using built-in help and prompts, a returning developer can tell which checkout the agent edits, what survives a stop and whether approving a change will update a host branch. When the relay withholds a change, the message explains why and how to review it. [R2](#r2-everyday-use)
4. A short demonstration shows what the agent can do, where the relay stops it and how the developer brings the work back. Every claim matches the release people can install.
5. Make the example easy to find from the repository. Prepare and, with explicit maintainer authorization, publish tailored introductions in relevant communities. Hand over the published links and any drafts awaiting publication. [R3](#r3-discovery)
6. Verify installation, upgrade and removal on a disposable host. Provide a copyable project setup, tested recipes and a diagram of the Git workflow. Check that both a person and a coding assistant can follow the public instructions without private project knowledge.
7. Assess Homebrew early and record the smallest practical next step. Package submission, acceptance and ongoing maintenance are outside this plan. [R4](#r4-maintenance)

## Implementation detail

### 1. Shorten the path to a working example

Check what someone can discover from the README opening and quick start alone. Show how to use an existing Containerfile, select a development stage with `DEV_TARGET_STAGE` and run a task without an agent. Make clear which protections apply automatically and which are optional. Keep the full settings reference off the critical path. Show that the same file still builds outside jailbox. [R1](#r1-first-session)

Follow the [README](../README.md) from a clean Linux host using the published package. Start before Podman is installed so missing prerequisites are visible. Put the shortest working terminal path first. Make it clear which commands run on the host, which run in the sandbox, what a successful step looks like and which downloads take time on first launch. Link to existing guides for alternatives.

Before installation, make it easy to see what jailbox installs, what it can access and where it stores work. Upgrade an existing installation and check that the sandbox work survives. Demonstrate that uninstall leaves sandboxes in place. Separately verify the [cleanup instructions](../docs/development.md#uninstalling) with disposable data, including how to save unpublished commits and home files before destructive cleanup.

Use a small disposable Git project with a committed failing test, a compatible development image, a review-required path and an unrelated unfinished host edit. Supply the project ready to run. Give a short agent prompt and equivalent manual steps. Include how to check Git identity, stop and resume, and clean up the example safely.

Record the walkthrough using the same steps. Show the host diff, fix the test on a sandbox branch, run the tests and commit. Show the relay withholding the branch because a protected file changed. Inspect and approve the change on the host, then bring the commit into a separate host branch. Show that the unfinished edit survived. Keep the written example usable on its own.

### 2. Make everyday work easy to understand and repeat

Repeat the task on an existing project. Start with its development image or adapt an existing example from the [image guide](../docs/image-compatibility.md). Check that the developer can find their tools, install dependencies, run the project's tests, commit, resume unfinished work and review the result. Verify the editor path as well as the terminal path. Explain what the developer needs to change when moving from the example to their repository.

Repeat the workflow with the walkthrough closed. Use the same words for the same actions in help, prompts and guides. Remove unnecessary steps and repeated questions while preserving required confirmations. Before a choice, explain its effect in plain language. For example, make clear that approving a commit lets it through the relay and bringing it into a host branch is a separate step.

Follow the recovery advice after a failed launch and a withheld change. Check that it identifies the problem, gives a safe next step and says where to run it. Keep routine success messages brief and make sure the advice works without guessing or risking unfinished work.

For each snag, first try the project's normal tool settings. Where jailbox causes the problem, fix it at the source and cover the failure. Where a prerequisite is unavoidable, explain how to satisfy it at the point of failure. Keep the quick start short. Verify any product fixes in a published build before advertising them.

Repeat the first session on a real Apple Silicon Mac when available. Record versions and distinguish installation, runtime and editor checks. Label a smoke test as such. If no Mac is available, state the gap and proceed with the verified Linux workflow.

### 3. Make project setup reusable

Give maintainers a minimal example they can commit alongside an existing development image and a short README section contributors can copy. Try it from a fresh clone. Reuse the project's build and test commands, leave personal preferences and credentials out of shared files and show contributors what to inspect before launch.

Build a small set of recipes around shared examples. Cover Python, Node.js and Go dependencies, writable caches and tests. Show how to start Claude Code or Codex, handle authentication without committing secrets and retain preferences. Link to worked examples for private Git access, network allowlists and host review. Reuse upstream instructions for provider-specific setup. Run the documented steps and label any unverified parts.

Give each task a stable heading, prerequisites, commands labelled by where they run, expected results and a way to recover. Give a coding assistant only the public guides and a disposable project. Check whether it can configure the project and run its tests without guessing flags, weakening protections or consulting jailbox internals. Correct gaps in the same instructions people use.

### 4. Make the project easy to evaluate

Add a small diagram showing the host checkout, sandbox clone, relay and remote. Trace a fetch and a reviewed commit through it. Make the diagram and walkthrough easy to link to individually. Keep the README concise and make the [comparison](../docs/comparison.md), platform evidence, license, release notes, [contribution guide](../CONTRIBUTING.md) and verified private vulnerability reporting route easy to find from the repository. Keep contributor material outside the installed README. Confirm any reporting channel with the maintainer before advertising it.

### 5. Publish where the workflow is relevant

Use the same concrete story in the repository description, README opening and demonstration. Make the example and the [security limits](../docs/security.md) easy to find. Explain that the default clone starts from committed work, host files can still supply launch inputs, outbound access is open by default and the relay controls only requests it receives. Keep the 11.6 report private.

Choose venues at publication time. Check that each is active, reaches developers who face the problem and welcomes maintainer posts. Disclose authorship and link directly to the working example. Adapt the introduction to the community.

| Possible venue | What to show |
|---|---|
| Show HN | A runnable example of fixing a test without disturbing unfinished host work |
| Coding agent communities | An agent working independently until a protected change needs host review |
| Podman and Linux communities | Reusing a project image and fetching through host Git without copying host credentials |
| Developer tooling communities | Running the same task from a script through [jailcore](../docs/automation.md) |

Prefer a few well-matched venues. Check relevant project directories and curated tool lists for a lasting link where jailbox meets the inclusion rules. Obtain approval before posting, submitting a listing or changing external repository settings.

### 6. Assess package managers independently

Start this assessment alongside the installation walkthrough. Keep the release installer available throughout. Check whether a maintained package already exists. Compare a [project-maintained Homebrew tap](https://docs.brew.sh/How-to-Create-and-Maintain-a-Tap) with the [requirements for Homebrew's main collection](https://docs.brew.sh/Acceptable-Formulae). A tap can distribute jailbox independently but leaves release updates and support with its maintainers. For the main collection, check how to build from source and test the installed bundle.

Identify who would maintain the package, what changes on each release and how to avoid conflicts between package-manager upgrades or removal and jailbox's own installer. Check that both commands and their runtime files stay together and that removing the package preserves user work. Record any external prerequisites, outstanding checks and the next step in a short recommendation. Continue the rest of the plan without waiting for external review.

Consider AUR, Nixpkgs or distribution repositories separately when a concrete installation problem or a willing package maintainer makes the work worthwhile. Leave repository creation, submissions and release automation for separately approved work.

### Design rationale

#### R1. First session

A supported workflow is easy to miss when the introduction teaches a different route first. A ready-to-run example lets developers judge the workflow before adapting a project or choosing an agent. Using the published package exposes gaps a prepared checkout can hide.

#### R2. Everyday use

A toy project can hide problems with dependency caches, Git identity and recovery. Repeating the task on an existing project tests whether jailbox saves effort after the first launch.

#### R3. Discovery

A concrete demonstration gives people a reason to try jailbox. A searchable example and relevant directory listings keep it discoverable after the announcement without requiring an ongoing campaign.

#### R4. Maintenance

Familiar package managers can simplify updates, but every package needs someone to keep it working across releases. Assessing feasibility early exposes long lead times without making distribution a prerequisite for a useful first session.
