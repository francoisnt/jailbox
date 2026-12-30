"""Independent state expectations and minimum operation coverage for the matrix."""

from typing import NamedTuple
import re


class Row(NamedTuple):
    key: str
    mode: str
    policy: str
    requested: str
    up: str
    status: str
    attachment: str
    recovery: str
    retained: str
    stopped: str


POLICIES = ("legacy", "false", "true", "empty", "corrupt", "newline")
BOOL = ("false", "true")
# Keep each contract on one line so related states can be compared directly.
# fmt: off
ROWS = [
    Row("absent", "plain", "none", "false", "success", "absent", "refuse", "none", "new", "absent"),
    Row("running", "plain", "false", "false", "success", "running", "allow", "none", "keep", "stopped"),
    Row("stopped", "plain", "false", "false", "success", "stopped", "refuse", "none", "keep", "stopped"),
    Row("stopped-egress", "egress", "false", "false", "success", "stopped", "refuse", "none", "keep", "stopped"),
    Row("networks-only", "egress", "false", "false", "success", "stopped", "refuse", "none", "keep", "stopped"),
    Row("stopped-ephemeral", "plain", "true", "true", "success", "stopped", "refuse", "none", "keep", "absent"),
    Row("mixed", "egress", "false", "false", "success", "running", "refuse", "none", "keep", "stopped"),
    Row("missing-proxy", "egress", "false", "false", "success", "running", "refuse", "none", "keep", "stopped"),
    Row("missing-dev", "egress", "false", "false", "success", "stopped", "refuse", "none", "keep", "stopped"),
    Row("orphan-ssh", "plain", "false", "false", "refuse", "stopped", "refuse", "stop", "keep", "stopped"),
    Row("partial-ssh", "plain", "none", "false", "refuse", "absent", "refuse", "stop", "new", "absent"),
    Row("missing-network", "plain", "false", "false", "refuse", "running", "refuse", "stop", "keep", "stopped"),
    Row("missing-internal", "egress", "false", "false", "refuse", "running", "refuse", "stop", "keep", "stopped"),
    Row("missing-networks", "egress", "false", "false", "refuse", "running", "refuse", "stop", "keep", "stopped"),
    Row("disconnected", "egress", "false", "false", "refuse", "running", "refuse", "stop", "keep", "stopped"),
    Row("unexpected-attachment", "egress", "false", "false", "refuse", "running", "refuse", "stop", "keep", "stopped"),
    Row("missing-digest", "egress", "false", "false", "refuse", "running", "refuse", "stop", "keep", "stopped"),
    Row("inconsistent-digest", "egress", "false", "false", "refuse", "running", "refuse", "stop", "keep", "stopped"),
    Row("mismatched-digest", "plain", "false", "false", "refuse", "running", "refuse", "stop", "keep", "stopped"),
    Row("mode-and-digest", "plain", "false", "true", "refuse", "running", "refuse", "reset", "delete", "stopped"),
    Row("mode-and-ssh", "plain", "false", "true", "refuse", "running", "refuse", "reset", "delete", "stopped"),
    Row("corrupt-and-digest", "plain", "corrupt", "false", "refuse", "stopped", "refuse", "reset", "delete", "stopped"),
    Row("collision-fallback", "egress", "false", "false", "success", "running", "allow", "none", "keep", "stopped"),
    Row("managed-blocks", "egress", "false", "false", "success", "running", "refuse", "none", "keep", "stopped"),
]
# fmt: on
for policy in POLICIES:
    for requested in BOOL:
        reuse = policy in ("legacy", "false") and requested == "false"
        ROWS.append(
            Row(
                f"home-{policy}-{requested}",
                "plain",
                policy,
                requested,
                "success" if reuse else "refuse",
                "stopped",
                "refuse",
                "none" if reuse else "stop" if policy == "true" else "reset",
                "keep" if reuse else "delete",
                "absent" if policy == "true" else "stopped",
            )
        )

SSH_DAMAGE = "missing symlink directory fifo owner mode server-pair client-pair authorized pin config parent-mode".split()
SSH_CLEANUP = {"ssh-" + d for d in ("missing", "symlink", "directory", "fifo", "parent-mode")}
SSH_STATE = ("plain", "false", "false", "refuse", "stopped", "refuse", "stop", "keep", "stopped")
ROWS.extend(Row("ssh-" + d, *SSH_STATE) for d in SSH_DAMAGE)
# Share only the final relaunch after proving the complete repaired baseline.
REPRESENTATIVES = {
    **dict.fromkeys(SSH_CLEANUP | {"ssh-owner", "ssh-mode"}, "ssh-mode"),
    **dict.fromkeys(
        ("ssh-server-pair", "ssh-client-pair", "ssh-authorized", "ssh-pin", "ssh-config"),
        "ssh-client-pair",
    ),
}

CONTRACTS = {"up": "launch", "stop": "stop", "reset": "reset", "--clean": "clean"}
SCENARIOS = {
    "up": (
        "false",
        "none",
        "new-ephemeral",
        "resume",
        "plain-network",
        "home-setup",
        "git-relay-new",
        "git-relay-existing",
        "git-relay-repair",
        "git-relay-remote-only",
        "git-relay-receipt-only",
        "git-relay-resume",
    ),
    "stop": BOOL,
    "reset": ("false",),
    "--clean": (*BOOL, "git-relay"),
}
PIECES = {"up.false": 4, "up.none": 4, "stop.false": 2}
# None marks a variant whose other steps have different arguments from full sweeps.
COVERED_BY = {
    "up.new-ephemeral": "up.none",
    "stop.true": "stop.false",
    "reset.false": "stop.false",
    "--clean.true": "--clean.false",
    "--clean.false": "stop.false",
    "up.resume": None,
    "up.plain-network": None,
    "up.home-setup": None,
    "up.git-relay-new": None,
    "up.git-relay-existing": None,
    "up.git-relay-repair": None,
    "up.git-relay-remote-only": None,
    "up.git-relay-receipt-only": None,
    "up.git-relay-resume": None,
    "--clean.git-relay": None,
}

# Each pattern must occur at least once, irrespective of the trace length.
LAUNCH = """internal-network external-network proxy-container development-container
state-directories proxy-filter-permissions proxy-config-permissions ssh-allocation
ssh-server-directory ssh-client-key ssh-server-key ssh-authorization ssh-private-permissions
ssh-public-permissions path-policy-file store-ssh-port ssh-publication ssh-staging-cleanup
launch-write-probes proxy-session-configuration""".split()
RELAY = [
    "git-clone",
    "path-policy-file",
    "git-prepare",
    "development-container",
    "sandbox-local-remote-configuration",
]
NEW_RELAY = ["review-remote-creation", "publish", "start", "relay-directory", "unpublished-clone"]
REMOVE_DEV = "remove container jailbox-project-[a-fA-F0-9]+"
CLEANUP = [
    "stop jailbox-project-[a-fA-F0-9]+",
    "stop .*-proxy",
    REMOVE_DEV,
    "remove container .*-proxy",
    "remove network .*-net-internal",
    "remove network .*-net-external",
]
HOME = "remove volume .*-home"
REQUIRED = {
    "launch.false": LAUNCH,
    "launch.none": [*LAUNCH, "home-creation-and-ownership"],
    "launch.new-ephemeral": [
        "home-creation-and-ownership",
        "development-container",
        "launch-write-probes",
        "proxy-session-configuration",
    ],
    "launch.resume": ["development-start", "proxy-start"],
    "launch.plain-network": ["plain-network"],
    "launch.home-setup": ["setup-recipient", "setup-execution", "setup-record-publication"],
    "launch.git-relay-resume": ["retire", "git-quiesce", "publish", "development-start", "start"],
    "launch.git-relay-existing": RELAY,
    "launch.git-relay-remote-only": ["git-prepare"],
    "launch.git-relay-receipt-only": ["git-prepare", "review-remote-creation"],
    "launch.git-relay-repair": [*RELAY, "review-remote-creation"],
    "launch.git-relay-new": [*RELAY, *NEW_RELAY],
    "stop.false": [*CLEANUP, "ssh-removal"],
    "stop.true": [HOME, "ssh-removal"],
    "reset.false": [HOME, "ssh-removal", "setup-record-removal"],
    "clean.true": [HOME],
    "clean.false": [
        *CLEANUP,
        HOME,
        "remove image .*-image",
        "remove image .*-proxy",
        "state-removal",
    ],
    "clean.git-relay": [REMOVE_DEV, "git-clean", "state-removal"],
}


def validate(commands):
    if not commands or len(set(commands)) != len(commands):
        raise ValueError("missing or duplicate lifecycle commands")
    for mapping in (CONTRACTS, SCENARIOS):
        if set(commands) != set(mapping):
            raise ValueError(
                f"missing or undeclared lifecycle mappings: {set(commands) ^ set(mapping)}"
            )
    scenarios = set()
    for command in commands:
        policies = SCENARIOS[command]
        if not policies or len(set(policies)) != len(policies):
            raise ValueError(f"missing or duplicate scenarios for {command}")
        for policy in policies:
            if not re.fullmatch("[a-z][a-z-]*", policy) or not REQUIRED.get(
                f"{CONTRACTS[command]}.{policy}"
            ):
                raise ValueError(
                    f"unknown contract or missing fault requirements for {command}.{policy}"
                )
            scenarios.add(f"{command}.{policy}")
    for key, count in PIECES.items():
        if key not in scenarios or count not in range(2, 10):
            raise ValueError(f"invalid split sweep {key}")
    for key in COVERED_BY:
        seen = set()
        current = key
        while current in COVERED_BY:
            if current in seen or current not in scenarios:
                raise ValueError(f"invalid covering chain for {key}")
            seen.add(current)
            current = COVERED_BY[current]
        if current not in scenarios and not (current is None and len(seen) == 1):
            raise ValueError(f"missing full covering sweep for {key}")
    rows = {row.key: row[1:] for row in ROWS}
    if len(rows) != len(ROWS) or any(not re.fullmatch("[a-z][a-z0-9-]*", k) for k in rows):
        raise ValueError("invalid or duplicate matrix rows")
    for key, rep in REPRESENTATIVES.items():
        if (
            REPRESENTATIVES.get(rep) != rep
            or rows.get(key) != SSH_STATE
            or rows.get(rep) != SSH_STATE
        ):
            raise ValueError(f"missing or non-equivalent representative for {key}")


def require_trace(command, policy, events):
    for role in REQUIRED[f"{CONTRACTS[command]}.{policy}"]:
        if not any(re.fullmatch("resource " + role, event) for event in events):
            raise ValueError(f"Missing fault coverage [{command}.{policy}]: {role}")


def applies(command, policy, event):
    scenario = f"{CONTRACTS[command]}.{policy}"
    if scenario in ("launch.false", "launch.none", "stop.false"):
        return True
    if scenario == "clean.false":
        return (
            event.startswith(("resource remove volume ", "resource remove image "))
            or event == "resource state-removal"
        )
    if scenario.startswith("launch.git-relay-"):
        if policy in ("git-relay-remote-only", "git-relay-receipt-only"):
            return event.removeprefix("resource ") in REQUIRED[scenario]
        if policy == "git-relay-resume":
            return event in (
                "resource proxy-start",
                "resource start",
                "resource development-start",
                "resource publish",
                "resource retire",
                "resource git-quiesce",
            )
        if event in ("resource publish", "resource start"):
            return policy == "git-relay-new"
        return event.removeprefix("resource ") in (*RELAY, *NEW_RELAY)
    if event.startswith("resource remove volume ") and scenario in (
        "stop.true",
        "reset.false",
        "clean.true",
    ):
        return True
    return any(re.fullmatch("resource " + role, event) for role in REQUIRED[scenario])
