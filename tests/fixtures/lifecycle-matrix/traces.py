"""Minimal healthy traces authored independently of matrix operation requirements."""

from pathlib import Path


def trace(command, policy):
    dev = "jailbox-project-abcdef012345"
    home = f"remove volume {dev}-home"
    launch = (Path(__file__).parent / "up.trace").read_text().splitlines()
    cleanup = (Path(__file__).parent / "cleanup.trace").read_text().splitlines()
    relay = [
        "git-clone",
        "git-prepare",
        "path-policy-file",
        "development-container",
        "sandbox-local-remote-configuration",
    ]
    if policy == "git-relay-remote-only":
        return ["resource git-prepare"]
    if policy == "git-relay-receipt-only":
        return ["resource git-prepare", "resource review-remote-creation"]
    if policy != "git-relay-existing":
        relay.append("review-remote-creation")
    if policy == "git-relay-new":
        relay.extend(["relay-directory", "unpublished-clone", "publish", "start"])
    if policy == "git-relay-resume":
        ops = ["retire", "git-quiesce", "publish", "development-start", "start"]
    elif policy == "git-relay":
        ops = ["remove container " + dev, "git-clean", "portal-removal", "state-removal"]
    elif policy.startswith("git-relay-"):
        ops = relay
    elif command == "up":
        if policy in ("none", "false"):
            if policy == "none":
                return [
                    "resource state-directories",
                    *launch,
                    "resource home-creation-and-ownership",
                ]
            return launch
        ops = {
            "new-ephemeral": [
                "home-creation-and-ownership",
                "development-container",
                "launch-readiness",
            ],
            "home-setup": ["setup-recipient", "setup-execution", "setup-record-publication"],
            "resume": ["proxy-start", "development-start"],
            "plain-network": ["plain-network"],
        }[policy]
    elif command == "reset":
        ops = [home, "setup-record-removal", "ssh-removal"]
    elif policy == "true":
        ops = [home] + (["ssh-removal"] if command == "stop" else [])
    elif command == "stop":
        return cleanup + ["resource ssh-removal"]
    else:
        return cleanup + [
            "resource " + item
            for item in (
                home,
                "remove image " + dev + "-image",
                "remove image " + dev + "-proxy",
                "git-clean",
                "portal-removal",
                "state-removal",
            )
        ]
    return ["resource " + event for event in ops]
