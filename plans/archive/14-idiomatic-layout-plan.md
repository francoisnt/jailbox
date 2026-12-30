# 14. Idiomatic Go and Python layout

## Intent

Start after plan 13 and complete this plan before v0.6.0. Arrange the repository the way Go and Python developers expect and ship fewer separate files. Users keep the same commands, configuration and sandbox behavior. [R1](#r1-timing)

### Required outcomes

1. **Python files are importable modules.** Every Python file uses underscores in its name. Suite names follow the filenames, so `tests/run dev bundle_install` replaces `tests/run dev bundle-install`. [R2](#r2-python-names)
2. **The Go module starts at the repository root.** `go build`, `go vet` and `go test` work from the root with standard package patterns. Each program and its private packages live together in `cmd/jailbox/`, `cmd/jailcore/` or `cmd/jailbox-container/`. The root `internal/` holds only code shared between programs or used by repository tools, and `src/` no longer exists. [R3](#r3-go-layout)
3. **The host commands carry their own data.** The machine command embeds the image build files, the proxy configuration and the container program for both architectures. The human command embeds its project templates. An installation needs the two commands, the Git remote helper link, the installer and the documentation. [R4](#r4-embedded-files)

### Constraints

- The frontend still reaches core only through its public commands. The three programs may share packages but cannot import each other's code, and shared packages cannot import a program's code. The Go compiler enforces this.
- Jailbox still refuses to run when its installed files are inside the project, and still checks that the frontend, core and container program come from the same build.
- Changing an embedded file or the container program still rebuilds the affected image. Unchanged inputs still reuse it.
- Installing from a checkout still needs neither Go nor Python on the host. Installing over v0.5.2 and uninstalling leave none of its files behind.
- Each program builds with an ordinary `go build ./cmd/NAME` once the files it embeds exist. A program that carries another is built after it, so `jailbox-container` comes before `jailcore`. The build script adds only the order, the pinned image versions, the target platforms and the release build settings.
- `just build` prepares everything in order: first the container programs and the image files with their pinned versions filled in, then the host programs that embed them. The prepared files stay out of Git. Checks and tests that need them run this preparation first. Building a host program without them fails. [R4](#r4-embedded-files)
- Every supported build, test and package run embeds files made from the current sources, never leftovers from an earlier build.
- A checkout build provides `git-remote-jailbox` beside the two commands. Adding that one directory to `PATH` is enough to run jailbox and `git fetch jailbox` from a checkout.
- Release tooling no longer reads v0.5.2's interface declarations. When v0.5.2 is the previous release, and only then, it skips the comparison, says so in the notes and requires the maintainer to choose the version bump. For any other release, declarations that cannot be read stop the release, even with a chosen bump. [R5](#r5-manual-version)
- Release notes always cover every eligible commit since the previous release. Commits that change only tests, repository tooling, generated output or dependency pins stay excluded. Moving files must not drop earlier eligible commits from the notes.
- Configuration, command names, machine output and the environment variables documented for automation do not change.

### Acceptance

All six gates pass after each step below. Compare the image contents, installed commands and generated API with the revision before this plan and explain every difference. Test installation, upgrade from v0.5.2 and uninstall on Linux, and through the release gates on macOS. Test a host review fetch using only the checkout's build directory on `PATH`. Preview v0.6.0 with `--bump minor`, and check that selecting a version without a bump is refused. Check that unreadable declarations in any other previous release fail with and without a bump. Test the automatic comparison between two fixture releases that both use the new layout. An added setting must be listed and select a patch bump, and a removed one must be listed as breaking and select a minor bump. A search of current files finds no references to removed paths or names, except the few that plan 17.2 removes after the release and the historical paths in plan 17.1.3, the saved comparison and the release notes. Archived plans keep theirs. Plan 17.1.3 repeats the VM assessment once plan 17.1.2 is complete.

### Non-goals

Keep the shell installer, build script and Go series reader, the shell used inside test images, archived plans and Git history. Do not change the installation directory, the public interface or security behavior. Plan 15 owns changes to Go structures and plan 17.2 the remaining v0.5.2 support.

## Implementation detail

Work in this order, with a separate review and commit for each step. Use `git mv` and keep pure moves apart from edits.

1. **Drop the v0.5.2 comparison.** In `src/internal/cmd/apidiff/`, remove `legacy`, its v0.5.2 test data and tests, and the rule in `compare.go` for commands moving to jailcore. Before removing the reader, save the final comparison with v0.5.2 in `plans/research/v0.6.0-interface-comparison.md`. Draft migration notes in `plans/research/v0.6.0-release-notes.md` that cover every listed change, including the split between `jailbox` and `jailcore`, and the topics listed in 17.1.3 for work already completed. This takes over the early check from plan 11 in `plans/archive/`. Plan 17.1.3 finishes the notes, including the topics from plans 16 and 17.
2. **Rename the Python files.** Update suite discovery, workflows, `just` recipes, guides and skills. Update the script name in the `versions.env` comment. The daily check runs the editor gate from the newest release and skips v0.5.2, so it only needs the new name.
3. **Move the Go module.** Put each program's private packages in its own `internal/` folder, such as `cmd/jailcore/internal/`. The frontend is a single package today and needs no such folder. Update the workflows, Go cache keys, `scripts/build-programs.sh`, `scripts/go-series.sh`, packaging, dependency updates, path protection examples and `.agents/skills/`. Update the current paths in `src/internal/cmd/apidiff/` and `scripts/lib/release_notes.py`. Keep the old paths that find commits made before the move. Build the checkout commands and the Git helper link into one ignored directory and remove the links `src/jailbox`, `src/jailcore` and `src/git-remote-jailbox`. Update the command name in the `AGENTS.md` rule about reviewing changes before running a checkout build on the host. Drop the removed links from it and from both implementation skills, and keep the rest of its scope. Remove the matching links inside the installation too, so the links the installer adds to the user's commands folder point straight at the programs.
4. **Embed the files.** `go:embed` reads only files in or below its own package's folder, so the image files and built container programs belong under `cmd/jailcore/`. Extend `scripts/build-programs.sh` to prepare them before it compiles the host programs, add `just build` as a thin recipe that runs it, and make it the documented command for contributors. The installer, tests and CI keep calling the script, because they cannot assume `just` is installed. Use the same preparation step in the dev suite and CI. Document that a fresh clone needs it before `go vet ./...` or `go test ./...`. Then remove the copied files from the installer and package checks, and replace the installed-file checks in core with checks of the running program.

### Design rationale

#### R1. Timing

v0.6.0 already changes the installed files and needs a final VM assessment. Shipping the new layout with it means users see one change instead of two, and release tooling never has to read a v0.6.0 with the old layout. The cost is a later release and a large set of moves to review.

#### R2. Python names

Python cannot import a file with a dash in its name using an ordinary import, and tools treat underscores as the convention. The cost is a change in the suite names developers type.

#### R3. Go layout

Go developers and tools expect `go.mod` at the root. The `src/` folder separates shipped code from tooling today, but package lists already state what ships. Keeping private packages inside each program's folder lets the compiler keep the programs apart without a separate check, and Go's own `go` command does the same. A single root `internal/` for everything would lose that protection. The move touches most paths once and makes file history slightly harder to follow.

#### R4. Embedded files

A command that carries its data cannot find a missing, outdated or modified file beside it, so several installer and startup checks become unnecessary. The core command grows by about 13 MB for the two container programs, whose uncompressed sizes are 6.4 and 6.1 MB today. Keeping the programs as separate files would avoid that growth but retain most of the installation checks. Go refuses to compile when an embedded file is missing, so an incomplete program cannot be built or shipped. The cost is that a fresh clone needs one build before all Go checks work, and running `go build` directly can embed an outdated container program, so the build script remains the supported way to build.

#### R5. Manual version

v0.5.2 declared its interface in Bash, so comparing with it needs a separate reader and test data that would be used for one release. The interface changes are already known and v0.6.0 is a minor release, so the maintainer can choose the version and check the notes by hand. Limiting the exception to that release keeps a later comparison failure from being bypassed by hand. The cost is that mistakes in those notes are not caught automatically this once. Comparison resumes with the release after v0.6.0. Testing it on the new layout now matters because the tool reads the declarations from inside the older release, which cannot be changed once published.

## Implementation report

### Step 1. Release comparison

- **Result.** Saved the last comparison with v0.5.2 and drafted migration notes before removing the Bash reader. Only that tag requires a manual bump. The candidate is still checked. No departures.
- **Review and convergence.** Codex gpt-6.3-astra and Claude claude-opus-5-6 accepted in one round. No findings or disagreements. Claude reproduced the saved comparison.
- **Decisions.** No user answers, provisional choices or deferrals.
- **Checks and limits.** Dev and release suites passed. The preview selected v0.6.0 with `--bump minor` and refused automatic selection. Fixtures cover missing declarations and later automatic comparisons. CI pending.

### Step 2. Python filenames

- **Result.** Switched scripts and suites to underscore names. Release notes still find commits under the old build script names.
- **Review.** The lead and reviewer found a test still assembling dashed filenames. It now lists both fixtures explicitly. The reviewer found modules hiding their own helpers or Python’s logging library. Nine moves fixed those imports.
- **Convergence.** The same agents agreed in two rounds. No disputes or user decisions.
- **Checks and limits.** Dev with all 77 named suites passed. Two script names remain in comments in the protected Containerfile until the host reviews the patch. Refresh it when the Go module moves. CI pending for this step.

### Step 3. Root Go module

- **Result.** Moved the programs and their private packages under `cmd/`. Checkout commands share `bin/`. Installed links point directly at programs. Uninstall older unreleased development builds before installing over them because their Git helper points to the old location.
- **Review.** The lead and reviewer reproduced Go reading unrelated logs. The module now ignores `testlog/`. The reviewer found the maintainer’s review command missed the new installer. It now includes `install.sh`.
- **Convergence.** The same agents accepted in two rounds, with no disputes or user decisions. The protected Containerfile and jailbox.conf comments await host review. Their old references remain until both patches are applied.
- **Checks and limits.** All 86 local checks passed, including checkout review fetch. On Linux, upgrading from the v0.5.2 tag and uninstalling succeeded. Command help and generated API matched the baseline. The proxy recipe changed only a comment. CI and macOS release checks remain pending.

### Step 4. Embedded files

- **Result.** The host commands carry the templates, image inputs and both Linux helpers. The build prepares them in an isolated copy to keep release and checkout data separate. The installed commands and helper link are unchanged from step 3.
- **Review.** The lead and reviewer caught missing build tools in a cancellation fixture. It now simulates preparation before lint. The reviewer reproduced stale inputs in standalone wrapper and matrix builds. Both now refresh first. ShellCheck flagged the new exports, so the script sets Go options per command.
- **Convergence.** Both agents accepted after three rounds. No disputes or new decisions. Both protected comment updates remain deferred.
- **Checks and limits.** All 86 checks, `just build`, root Go build, vet and tests, Linux upgrade and uninstall under both umasks passed. The generated API and help match. The image inputs match except for the proxy comment and rebuilt helpers with new Go package paths. Embedded copies match prepared files. CI and macOS release checks remain pending.
