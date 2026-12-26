# 14. Idiomatic Go and Python layout

## Intent

Complete this plan before v0.6.0. Arrange the repository the way Go and Python developers expect and ship fewer separate files. Users keep the same commands, configuration and sandbox behavior. [R1](#r1-timing)

### Required outcomes

1. **Python files are importable modules.** Every Python file uses underscores in its name. Suite names follow the filenames, so `tests/run dev bundle_install` replaces `tests/run dev bundle-install`. [R2](#r2-python-names)
2. **The Go module starts at the repository root.** `go build`, `go vet` and `go test` work from the root with standard package patterns. Each program and its private packages live together in `cmd/jailbox/`, `cmd/jailcore/` or `cmd/jailbox-container/`. The root `internal/` holds only code shared between programs or used by repository tools, and `src/` no longer exists. [R3](#r3-go-layout)
3. **The host commands carry their own data.** The machine command embeds the image build files, the proxy configuration and the container program for both architectures. The human command embeds its project templates. An installation needs the two commands, the Git remote helper link, the installer and the documentation. [R4](#r4-embedded-files)

### Constraints

- The frontend still reaches core only through its public commands. The three programs may share packages but cannot import each other's code, and shared packages cannot import a program's code. The Go compiler enforces this.
- Jailbox still refuses to run when its installed files are inside the project, and still checks that the frontend, core and container program come from the same build.
- Changing an embedded file or the container program still rebuilds the affected image. Unchanged inputs still reuse it.
- Installing from a checkout still needs neither Go nor Python on the host. Installing over v0.5.2 and uninstalling leave none of its files behind.
- `go vet` and Go unit tests work in a clean checkout, before any container program is built. A command built without its container program must fail with instructions, and packaging must refuse it.
- A checkout build provides `git-remote-jailbox` beside the two commands. Adding that one directory to `PATH` is enough to run jailbox and `git fetch jailbox` from a checkout.
- Release comparison and release notes still work with v0.5.2 as the previous release. Plan 15 removes that support later.
- Configuration, command names, machine output and the environment variables documented for automation do not change.

### Acceptance

All six gates pass after each step below. Compare the image contents, installed commands and generated API with the revision before this plan and explain every difference. Test installation, upgrade from v0.5.2 and uninstall on Linux, and through the release gates on macOS. Test a host review fetch using only the checkout's build directory on `PATH`. Preview the v0.6.0 release notes and API comparison. A search of current files finds no references to removed paths or names, except those needed to read v0.5.2 until plan 15. Archived plans keep theirs. Plan 11 then repeats the VM assessment on the resulting package.

### Non-goals

Keep the shell installer, build script and Go series reader, the shell used inside test images, archived plans and Git history. Do not change the installation directory, the public interface or security behavior. Plan 15 owns the remaining Go cleanup.

## Implementation detail

Work in this order, with a separate review and commit for each step. Use `git mv` and keep pure moves apart from edits.

1. **Rename the Python files.** Update suite discovery, workflows, `just` recipes, guides and skills. The daily check runs the editor gate from the newest release and skips v0.5.2, so it only needs the new name.
2. **Move the Go module.** Put each program's private packages in its own `internal/` folder, such as `cmd/jailcore/internal/`. The frontend is a single package today and needs no such folder. Update the workflows, Go cache keys, `scripts/build-programs.sh`, `scripts/go-series.sh`, packaging, dependency updates, path protection examples and `.agents/skills/`. Update the current paths in `src/internal/cmd/apidiff/` and `scripts/lib/release_notes.py`, and keep the ones v0.5.2 used. Build the checkout commands and the Git helper link into one ignored directory and remove the links `src/jailbox`, `src/jailcore` and `src/git-remote-jailbox`. Remove the matching links inside the installation too, so the links the installer adds to the user's commands folder point straight at the programs.
3. **Embed the files.** `go:embed` reads only files in or below its own package's folder, so the image files and built container programs belong under `cmd/jailcore/`. The files must exist at compile time. Make the build script produce the container programs first, and let ordinary Go commands compile without them. Then remove the copied files from the installer and package checks, and replace the installed-file checks in core with checks of the running program.

### Design rationale

#### R1. Timing

v0.6.0 already changes the installed files and needs a final VM assessment. Shipping the new layout with it means users see one change instead of two, and release tooling never has to read a v0.6.0 with the old layout. The cost is a later release and a large set of moves to review.

#### R2. Python names

Python cannot import a file with a dash in its name using an ordinary import, and tools treat underscores as the convention. The cost is a change in the suite names developers type.

#### R3. Go layout

Go developers and tools expect `go.mod` at the root. The `src/` folder separates shipped code from tooling today, but package lists already state what ships. Keeping private packages inside each program's folder lets the compiler keep the programs apart without a separate check, and Go's own `go` command does the same. A single root `internal/` for everything would lose that protection. The move touches most paths once and makes file history slightly harder to follow.

#### R4. Embedded files

A command that carries its data cannot find a missing, outdated or modified file beside it, so several installer and startup checks become unnecessary. The core command grows by about 13 MB for the two container programs, whose uncompressed sizes are 6.4 and 6.1 MB today. Keeping the programs as separate files would avoid that growth but retain most of the installation checks.
