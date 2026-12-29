# Limits with large projects and incomplete history

Measured on 2026-12-29 at commit `e4f3ead` for `17.1.1-relay-copies-plan.md` and `17.1.2-large-projects-plan.md`. It records how the relay and the permission pass behave with long histories, many files, many branches, and shallow or partial checkouts.

## Setup and limits

- Linux 6.12, Git 2.47.3, 16 processors, local ext4 disk. Single runs, so treat small differences as noise.
- Except where noted, the tests ran jailbox's own relay and permission code in a scratch copy, with generated projects and the package's test fixtures.
- Not tested: Git 2.34, macOS, containers or a complete `jailbox` launch.

## Long histories and many files

Times in seconds. Two values are a first and a repeated run. With shared commits, review and push used one branch.

| Case | Check | Host fetch | Review: prepare | Approve | Push |
|---|---|---|---|---|---|
| 300 commits | 0.47 | 0.53, 0.48 | 0.92 | 0.41 | 0.42 |
| 10 branches sharing 300 commits | not run | 3.86, 3.57 | 0.78 | 0.38 | 0.40 |
| 5,000 commits | refused after 5.5 | 6.6, 5.9 | 13.7 | 7.05 | 6.9 |
| One commit, 220,000 files | 1.32 | 3.44, 0.49 | 3.10 | 1.07 | 1.97 |

One commit with 20,000 files took at most 0.5 seconds for each step. The refused check said only "the relay could not check the pushed history". A 17 MB review-required file was refused with "review-required contents exceed the 16 MiB display limit".

## Many remote branches

- **20,000:** first fetch 5.45 s, second 1.27 s, check 0.33 s, review 1.02 s, push 2.10 s.
- **100,000:** the first `git ls-remote` through the relay took 12.17 s. Every later request failed with "could not read jailbox-upstream-view", because that record had passed its 4 MiB read limit.

## Work repeated in the project folder

| Operation | 20,000 files | 200,000 files |
|---|---|---|
| Permission pass | 0.16 s | 1.5 s |
| `git status`, for comparison | 0.09 s | 0.88 s |
| Hidden path check | 0.13 s | 0.9 s |
| Look for uncommitted work | 0.19 s | 0.89 s |
| Clone creation | 1.04 s | 7.47 s |

The permission pass took the same time with and without protected paths. A rebase of 20 commits ran `post-commit` 20 times, and `post-checkout` and `post-rewrite` once each.

## Shallow history

**Shallow host checkout.** Create the host project with `git clone --depth=2`, launch, and commit in the sandbox clone.

- `git push jailbox-check` fails with "shallow update not allowed".
- `git fetch jailbox` exits 0, prints nothing and fetches nothing. Review says the sandbox branch does not exist.
- A direct push to a host remote works.
- `git fetch --unshallow origin` in the sandbox repairs everything.

**Old work shown as current.** Review a sandbox branch, then give it new commits above a cut-off the relay does not know.

- `git fetch jailbox` exits 0 without output.
- `jailbox review NAME` succeeds and shows the old commits. Without a name it fails on every attempt with "the sandbox branch moved during preparation; run review again".
- If the relay already has the history below the cut-off, the update is accepted.

**Shallow host remote.** A sandbox `git fetch origin` exits 0 and `origin/main` stays old.

In the silent cases Git prints `warning: rejected refs/heads/NAME because shallow roots are not allowed to be updated` and exits 0. The relay does not pass the warning on.

## Shallow mirrors

Bare copies downloaded from GitHub with `git clone --bare --depth 1 --no-single-branch`, which keeps the latest commit of every branch and tag. The full sizes are those in `relay-copy-costs.md`, from ordinary clones.

| Project | Full | Shallow |
|---|---|---|
| `git/git` | 331 MB | 103 MB |
| `golang/go` | 499 MB | 193 MB |

Only size was measured. No relay code ran with a shallow mirror, and its history check refuses one.

## Partial host checkout

A host project cloned with missing file contents failed at launch with "could not create independent sandbox clone", without naming the cause.
