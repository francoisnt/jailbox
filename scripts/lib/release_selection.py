"""One immutable release range and bump policy for local requests and Actions."""

from dataclasses import dataclass
import subprocess

from compatibility_history import TAG
from dependency_updates import version_tuple
from public_api import compare
from release_git import ROOT, commit, git

BUMPS = ("patch", "minor", "major")


def higher(*levels):
    return max(filter(None, levels), key=BUMPS.index, default=None)


@dataclass(frozen=True)
class Release:
    tag: str
    previous: str
    target: str
    changes: str
    automatic: str
    reason: str

    def select(self, minimum=None, first_major=False):
        major, minor, patch = version_tuple(self.tag[1:]) if self.tag else (0, 0, 0)
        level = higher(self.automatic, minimum)
        reason = self.reason
        if first_major:
            if minimum or major:
                raise ValueError("--first-major requires a pre-1.0 release and no --bump")
            level = "major"
            reason = "First stable major release requested"
        elif not level:
            raise ValueError("after v0.5.2 choose an explicit bump (use --bump minor for v0.6.0)")
        elif level != self.automatic:
            reason = f"Requested minimum bump {level} (policy: {reason})"
        version = {
            "patch": f"v{major}.{minor}.{patch + 1}",
            "minor": f"v{major}.{minor + 1}.0",
            "major": f"v{major + 1}.0.0",
        }[level]
        try:
            git("rev-parse", "--verify", "--quiet", f"refs/tags/{version}")
        except subprocess.CalledProcessError as error:
            if error.returncode != 1:
                raise
        else:
            raise ValueError(f"tag already exists: {version}")
        return version, reason


def compare_release(tag, previous, target):
    if tag == "v0.5.2":
        # Validate the candidate alone, just as for an initial release.
        compare(ROOT, "", target)
        return "manual", "Skipped automatic interface comparison with v0.5.2."
    return compare(ROOT, previous, target)


def inspect_release(*, require_published=False):
    target = commit("HEAD")
    tags = git("tag", "--list", "--sort=-v:refname", "v[0-9]*.[0-9]*.[0-9]*").splitlines()
    latest = tags[0] if tags else ""
    if latest and not TAG.fullmatch(latest):
        raise ValueError(
            f"invalid version '{latest}' (expected vMAJOR.MINOR.PATCH without leading zeros)"
        )
    if require_published and tags:
        remote = git("ls-remote", "--refs", "--tags", "origin")
        published = {line.split("\t")[1] for line in remote.splitlines()}
        for tag in tags:
            if f"refs/tags/{tag}" not in published:
                raise ValueError(
                    f"local release tag is not on origin: {tag} (delete it with: git tag -d {tag})"
                )
    previous = commit("refs/tags/" + latest) if latest else ""
    change, notes = compare_release(latest, previous, target)
    stable = bool(latest and not latest.startswith("v0."))
    level, reason = {
        "manual": ("", notes),
        "initial": ("minor", "Initial public release"),
        "unchanged": ("patch", "Public API items were unchanged"),
        "breaking": ("major" if stable else "minor", "Breaking public API changes"),
        "added": ("minor" if stable else "patch", "Public API items were added"),
    }[change]
    if not stable and change in ("breaking", "added"):
        reason += " before v1.0.0"
    return Release(latest, previous, target, notes, level, reason)
