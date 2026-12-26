# 14. Idiomatic Go and Python layout

## Intent

Start after v0.6.0 is published. Arrange the repository the way Go and Python developers expect, ship fewer separate files, and remove the code that exists only to read v0.5.2. Users keep the same commands, configuration and sandbox behavior. [R1](#r1-timing)

### Required outcomes

1. **Bridges to v0.5.2 are gone.** Once v0.6.0 is the previous release, nothing reads Bash declarations, the paths of older releases or the compatibility history's Bash column. [R1](#r1-timing)
2. **Python files are importable modules.** Every Python file uses underscores in its name. Suite names follow the filenames, so `tests/run dev bundle_install` replaces `tests/run dev bundle-install`. [R2](#r2-python-names)
3. **The Go module starts at the repository root.** `go build`, `go vet` and `go test` work from the root with standard package patterns. Entry points live under `cmd/`, private packages under `internal/`, and `src/` no longer exists. [R3](#r3-go-layout)
4. **The host commands carry their own data.** The machine command embeds the image build files, the proxy configuration and the container program for both architectures. The human command embeds its project templates. An installation needs the two commands, the Git remote helper link, the installer and the documentation. [R4](#r4-embedded-files)
5. **Go code uses Go shapes.** Related values are grouped in named types instead of long lists of strings, and the private value the frontend passes to core has a documented name and one declaration. [R5](#r5-go-shapes)

### Constraints

- The frontend still reaches core only through its public commands. Core, frontend and container packages still cannot import each other's private code, enforced by the compiler or an automatic check.
- Jailbox still refuses to run when its installed files are inside the project, and still checks that the frontend, core and container program come from the same build.
- Changing an embedded file or the container program still rebuilds the affected image. Unchanged inputs still reuse it.
- Installing from a checkout still needs neither Go nor Python on the host. Installing over v0.6.0 and uninstalling leave none of its files behind.
- `go vet` and Go unit tests work in a clean checkout, before any container program is built. A command built without its container program must fail with instructions, and packaging must refuse it.
- Release comparison and release notes work when the previous release is v0.6.0, whose files are under `src/`. The daily check of the newest release works for v0.6.0 as well as for releases with the new names.
- Configuration, command names, machine output and the environment variables documented for automation do not change.

### Acceptance

All six gates pass after each step below. Compare the image contents, installed commands and generated API with v0.6.0 and explain every difference. Test installation, upgrade from v0.6.0 and uninstall on Linux, and through the release gates on macOS. Run a simulated release from v0.6.0 to the new layout, including its notes and API comparison. A search of current files finds no references to removed paths or names. Archived plans keep theirs.

### Non-goals

Keep the shell installer, build script and Go series reader, the shell used inside test images, archived plans and Git history. Do not change the installation directory, the public interface or security behavior.

## Implementation detail

Work in this order, with a separate review and commit for each step. Use `git mv` and keep pure moves apart from edits.

1. **Remove the bridges.** In `src/internal/cmd/apidiff/`, remove `legacy`, its v0.5.2 test data and tests, and the rule in `compare.go` for commands moving to jailcore. Remove the paths no v0.6.0 file uses from `SHIPPED_PATHS` in `scripts/lib/release_notes.py`, the v0.5.2 exception in `scripts/plan-release-check.py` and the dropped column in `parse_rows` in `scripts/lib/compatibility_history.py`. Before removing the last one, confirm that the published history has the current header.
2. **Rename the Python files.** Update suite discovery, workflows, `just` recipes, guides and skills. The daily check runs `tests/ci/editor-gate.py` from the released commit, so keep finding that name for v0.6.0.
3. **Move the Go module.** Update the workflows, Go cache keys, `scripts/build-programs.sh`, `scripts/go-series.sh`, packaging, dependency updates, path protection examples and `.agents/skills/`. `apidiff` and the release notes read the previous release, so accept v0.6.0's `src/` paths until a release with the new layout is published. Build the checkout commands into one ignored directory and remove the links `src/jailbox`, `src/jailcore` and `src/git-remote-jailbox`. Remove the matching links inside the installation too, so the links the installer adds to the user's commands folder point straight at the programs.
4. **Embed the files.** `go:embed` needs its files to exist at compile time. Make the build script produce the container programs first, and let ordinary Go commands compile without them. Then remove the copied files from the installer and package checks, and replace the installed-file checks in core with checks of the running program.
5. **Reshape the Go code.** Start with `machine` and `launch` in `src/host/core/internal/commands/`, then review other structures with many string fields. Replace `_JAILBOX_LAUNCH_CHECK` with one shared declaration used by both programs. Change only code that becomes easier to read.

### Design rationale

#### R1. Timing

The v0.6.0 release compares itself with v0.5.2, so its bridges must work until it is published. Moving every source file just before that release would also invalidate the reviews and VM assessment already done. Waiting keeps the old layout for one more release.

#### R2. Python names

Python cannot import a file with a dash in its name, and tools treat underscores as the convention. The cost is a change in the suite names developers type.

#### R3. Go layout

Go developers and tools expect `go.mod` at the root. The `src/` folder separates shipped code from tooling today, but package lists already state what ships. The move touches most paths once and makes file history slightly harder to follow.

#### R4. Embedded files

A command that carries its data cannot find a missing, outdated or modified file beside it, so several installer and startup checks become unnecessary. The core command grows by about 13 MB for the two container programs, whose uncompressed sizes are 6.4 and 6.1 MB today. Keeping the programs as separate files would avoid that growth but retain most of the installation checks.

#### R5. Go shapes

Fields such as `dev, proxy, network, home, generation` are all plain strings, so the compiler cannot catch two being swapped. Grouping them documents what belongs together. Rewriting every structure would add review work without that benefit.
