# Relay copy costs

Measured on 2026-12-29 at commit `e4f3ead` for `17.1.1-relay-copies-plan.md`. It records how to reproduce four relay problems and what each way of copying Git history costs.

## Setup and limits

- Linux 6.12, Git 2.47.3, 16 processors, local ext4 disk.
- Two public repositories, fully cloned from GitHub: `git/git` (331 MB in `.git`, 8 branches, 1,023 tags) and `golang/go` (499 MB, 66 branches, 505 tags). Each got a second remote, `upstream`, with the same branches as `origin`, to stand in for a fork.
- Almost all figures are single runs. The two repositories were usually measured at the same time, so timings include some competition. Treat differences of a few seconds as noise.
- "Relay code" means a scratch copy of the `gitrelay` package running its own test fixture. "Imitation" means the same Git commands run from a script, with `GIT_CONFIG_GLOBAL=/dev/null` and `GIT_CONFIG_NOSYSTEM=1`.
- Not tested: Git 2.34, macOS, small projects, container startup, or a complete `jailbox` launch.

## Problems and how to reproduce them

All use `newRelayFixture` in hold mode, run Git in the sandbox clone and were reproduced in the relay code.

### First check refused

1. Before the fixture creates the clone, commit a 140 MB file of random bytes to the host project.
2. Without fetching, commit one small file in the clone.
3. Run `git push jailbox-check HEAD`.

Result: `fatal: pack exceeds maximum allowed size (128.00 MiB)`. After `git fetch origin`, the same push passed in 53 ms. With 20 MB of history, the first push passed but uploaded everything.

### Renamed branch

1. Create `a` upstream and fetch through the relay.
2. Delete `a` upstream, create `a/b`, and fetch again.

Result: `could not fetch from host remote origin` on every fetch, also after a relaunch. The cause is Git itself:

| Operation | `a` to `a/b` | `a/b` to `a` |
|---|---|---|
| `git fetch --atomic --prune` | crashes, exit 134, refs unchanged | crashes, exit 134, refs unchanged |
| `git fetch --prune` | works | works |
| one `update-ref` transaction that deletes the old name and creates the new | fails, exit 128 | not tried |

The crash message is `BUG: refs.c:2278: abort called on a closed reference transaction`. A fetch without `--atomic` in which one ref is locked still exits 1. With `--atomic` removed from the mirror and incoming fetches, the relay reproduction worked and the package's existing tests passed. The same conflict in incoming and served storage follows from these commands, but was not reproduced through the relay.

### Slow checks

The fixture's host project was reset to the `git/git` history. After a fetch, one small commit was pushed to `jailbox-check` repeatedly.

| Version | Time per check |
|---|---|
| Today | 2.7 to 2.9 s |
| Without `core.alternateRefsCommand=true`, dropping the refs Git then lists | 0.07 s, also for a new commit |

The package's existing tests passed with the trial version. In an imitation, the history walk alone took 2.97 s (`git/git`) and 2.45 s (`golang/go`), against 0.01 s when stopping at the known tip.

Without remotes, an imitation used 60,000 generated commits, an incoming repository holding that history, and Git's real `receive-pack`. Each run sent one new commit, 170 bytes.

| Version | Whole receive operation |
|---|---|
| Today | 0.91 s |
| Setting removed, incoming has a branch for its history | 0.06 s |
| Setting removed, incoming has no branch | 0.96 s |

### Repeated downloads

1. Use an upstream path containing `%`, which `hostinputs.Destination` treats as sensitive, and 20 MB of history.
2. Fetch through the relay, then relaunch.

Result: the mirror went from 21 MB to 1 MB. With an ordinary address and 140 MB of history, it stayed at 141 MB.

## Cost of each copy

Imitation, except where noted.

| Step | `git/git` | `golang/go` |
|---|---|---|
| Sandbox clone, today | 16.2 s | 22.9 s |
| Import both remotes' tracking branches into the clone | 3.9 s | 2.8 s |
| Clone with `--single-branch --no-tags` | 15.3 s, `.git` 320 MB instead of 333 | 22.0 s, 478 MB instead of 508 |
| Seed the first mirror from the host | 18.8 s | 25.6 s |
| Seed the second mirror | 20.3 s | 24.0 s |
| Clean copy of a mirror at first use | 19.0 s | 19.4 s |
| First sandbox fetch in the relay code, which includes the clean copy | 14.5 to 19.4 s | not run |
| Clone and both mirrors at the same time | 24.4 s | 33.8 s |
| Plain file copy of a mirror | 0.1 s | 0.1 s |
| `git repack -a -d` in a mirror | 8 to 9 s | 10 s |
| `git pack-objects` from the host, written directly | 5.4 s | 6.6 s |
| Connectivity check of that result | 3.1 s | 2.4 s |
| Rehashing every object in it with `git index-pack` | 14.1 s | 23.2 s |
| Fill incoming and two mirrors from the finished clone | 0.35 s | not run |
| Clean copy with `git pack-objects` from a filled mirror | 6.0 s, no unreachable objects left | not run |
| GitHub: `ls-remote`, and a fetch with nothing new | 0.4 s, 0.3 s | not run |

In one seed of `git/git`, Git spent about 8 s writing the pack, up to 14 s receiving and verifying it at partly the same time, and about 4 s checking that history was complete. Downloading a mirror from GitHub without a seed was measured earlier at 75 to 121 s, in `10.3-git-clone-relay-plan.md`.

### Commands

```bash
# Sandbox clone
git clone --no-local --no-hardlinks --template= --origin=src --branch=BRANCH HOST CLONE
# Seed a mirror. Standard input lists +refs/remotes/NAME/BRANCH:refs/heads/BRANCH
git -C MIRROR fetch --atomic --no-tags --no-auto-gc --no-write-fetch-head --stdin -- HOST
# Clean copy, today
git -C CLEAN fetch --atomic --no-tags --no-auto-gc --no-write-fetch-head -- MIRROR \
  '+refs/heads/*:refs/heads/*' '+refs/tags/*:refs/tags/*'
# Fill a repository from the finished clone, then create its refs with update-ref --stdin
cp -R CLONE/.git/objects/. REPOSITORY/objects/
# Direct clean copy. Standard input lists the exact object IDs of the refs to keep
git -C MIRROR pack-objects -q --revs --delta-base-offset CLEAN/objects/pack/pack
```

## Damaged or incomplete sources

A small repository was damaged in different ways and copied both ways.

| Source | `pack-objects` written directly | Local fetch, as today |
|---|---|---|
| Intact | works, full `fsck` passes | works |
| One flipped byte in a pack | refused | refused |
| Missing object | refused | refused |
| Loose object replaced by another valid object | **accepted**, only a full `fsck` notices | refused |
| Shallow repository | **accepted**, history incomplete | leaves the branch out with a warning |

The direct copy therefore needs its own check for shallow sources, and must not read from the host checkout.

A mirror made by a direct copy with a replaced file, and another with a replaced folder listing, were then used as sources. Both a fetch from them and a push from them were refused. Their connectivity check still passed, so the relay's automatic repair would not notice, and that remote would keep failing.

Only loose objects escape the check. Git stores small fetches as loose objects by default: a fetch of three commits left nine. With `fetch.unpackLimit=1` it left none, and a direct copy of that repository passed a full `fsck`.
