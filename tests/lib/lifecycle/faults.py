"""Discover real operations, interrupt each selected point and exercise recovery."""

import os
import re
import shlex
import time

from runner_log import ROOT
from . import relay
from .contracts import CONTRACTS, require_trace
from .observe import LIB, cleanup, observe, service, proxy_url, subnet
from .processes import append, require
from .rows import identifier


def setup_marker(f):
    require(
        f.podman("unshare", "cat", f.volume_path() / "setup-marker") == "initialized"
        and (f.state / "home-setup-complete").is_file(),
        "missing home setup or completion record",
    )


def baseline(f, contract, policy):
    if contract == "launch" and policy == "resume":
        f.construct("stopped-egress", "egress", "false", "false")
        old = f.port.read_text().strip()
        f.port.write_text("65534\n" if old == "65535" else "65535\n")
    elif contract == "launch" and policy in ("false", "plain-network", "none", "new-ephemeral"):
        if policy in ("false", "plain-network"):
            f.construct(
                "home-false-false",
                "plain" if policy == "plain-network" else "egress",
                "false",
                "false",
            )
            if policy == "false":
                f.nested_lane()
        else:
            f.construct(
                "absent", "egress", "none", "true" if policy == "new-ephemeral" else "false"
            )
        f.hidden_lane()
    elif (contract, policy) in (("launch", "home-setup"), ("reset", "false")):
        reset = contract == "reset"
        f.construct("absent", "egress" if reset else "plain", "none", "false" if reset else "true")
        f.configure(HOME_SETUP_SCRIPT="setup-home.sh")
        script = f.project / "setup-home.sh"
        script.write_text('#!/bin/sh\nprintf initialized > "$HOME/setup-marker"\n')
        script.chmod(0o755)
        if reset:
            f.expect("up")
            setup_marker(f)
            f.seed()
    elif contract in ("stop", "clean") and policy in ("false", "true"):
        f.construct("running", "egress", policy, policy)
    elif (
        contract == "launch"
        and policy
        in (
            "git-relay-new",
            "git-relay-existing",
            "git-relay-repair",
            "git-relay-remote-only",
            "git-relay-receipt-only",
            "git-relay-resume",
        )
    ) or (contract, policy) == ("clean", "git-relay"):
        resume = policy == "git-relay-resume"
        f.construct("absent", "egress", "none", "false" if resume else "true")
        relay.prepare(f)
        if policy == "git-relay-new":
            return
        f.expect("up")
        relay.ready(f)
        if contract == "clean":
            return
        if resume:
            f.seed()
        else:
            f.expect("stop")
        (f.clone / "unpublished-marker").write_text("retained")
        if resume:
            path = f.clone / "relay-baseline"
            path.chmod(path.stat().st_mode | 0o200)
            f.podman("stop", f.dev)
        elif policy in ("git-relay-repair", "git-relay-receipt-only"):
            f.git("remote", "remove", "jailbox")
        if policy in ("git-relay-repair", "git-relay-remote-only"):
            (f.relay / "review-registration").unlink()
        if policy in ("git-relay-receipt-only", "git-relay-remote-only"):
            f.git("update-ref", "refs/remotes/jailbox/keep", "HEAD")
    else:
        raise ValueError(f"No starting state defined for {contract}:{policy}")


def inventory(f, running, container_id):
    if running:
        return "running"
    if container_id:
        return "stopped"
    for kind, names in (
        ("container", (f.proxy,)),
        ("network", f.networks),
        ("volume", (f.volume,)),
    ):
        if any(f.exists(kind, n) for n in names):
            return "stopped"
    return "absent"


def retry(probe):
    for attempt in range(3):
        if attempt:
            time.sleep(1)
        if probe():
            return True
    return False


def attachment(f, actual, live=False):
    if not actual or (
        f.egress
        and (
            not f.exists("container", f.proxy)
            or f.podman("container", "inspect", f.proxy, "--format", "{{.State.Running}}") != "true"
        )
    ):
        return "refuse"
    receipt = f.generation / "container-id"
    if not receipt.is_file() or not (f.generation / "ssh_config").is_file():
        return "refuse"
    forwarding = f.state / "forwarding"
    if not live and f.env["JAILBOX_CONFIG_GIT_RELAY"] != "off":
        if not (
            (forwarding / "manifest").is_file()
            and (forwarding / "control.sock").is_socket()
            and (forwarding / "requests.sock").is_socket()
        ):
            return "refuse"
    if (
        f.env.get("JAILBOX_CONFIG_HOME_SETUP_SCRIPT")
        and not (f.state / "home-setup-complete").is_file()
    ):
        return "refuse"
    if receipt.read_text().strip() != actual:
        return "refuse"

    def ssh(command):
        return f.ssh("-o", "ConnectTimeout=3", f.dev, command, check=False)

    def probe():
        check = f.run(
            ROOT / "bin/jailcore",
            "service",
            "dev",
            "check",
            forwarding,
            actual,
            check=False,
        )
        if check.returncode:
            return False
        challenge, expected = check.stdout.decode().split()
        result = ssh("/usr/local/lib/jailbox/jailbox-container dev probe " + shlex.quote(challenge))
        return not result.returncode and result.stdout.decode().rstrip("\n") == expected

    if not retry(lambda: not ssh("true").returncode) or live and not retry(probe):
        return "refuse"
    if (
        f.egress
        and f.run(
            "podman",
            "exec",
            "-i",
            f.dev,
            "bash",
            "-s",
            "--",
            proxy_url(subnet(f)),
            input=(LIB / "sandbox/check-fault-proxy.sh").read_bytes(),
            check=False,
        ).returncode
    ):
        return "refuse"
    return "allow"


def observe_fault(f, phase, workload="full", live=False):
    running = False
    container_id = ""
    if f.exists("container", f.dev):
        state, container_id = f.podman(
            "container", "inspect", f.dev, "--format", "{{.State.Running}} {{.Id}}"
        ).split()
        require(state in ("true", "false"), "invalid development container state")
        running = state == "true"
    observe(
        f,
        phase,
        inventory(f, running, container_id),
        attachment(f, container_id if running else "", live),
        workload,
    )


def partial_cleanup(f, contract, policy):
    if f.exists("container", f.dev):
        require(
            (f.generation / "key").is_file() and (f.generation / "container-id").is_file(),
            "lost credentials before development container",
        )
        f.present("volume", f.volume)
        f.present("network", f.internal)
    if f.exists("container", f.proxy):
        f.present("network", f.internal, f.external)
        f.present("volume", f.volume)
    if not f.exists("volume", f.volume):
        f.absent("network", *f.networks)
    elif policy == "false":
        f.marker("keep")
    if contract == "stop" and policy == "false":
        f.present("volume", f.volume)


def published(f, previous=""):
    mapping = f.podman("port", f.dev, "2222/tcp")
    match = re.fullmatch(r"127\.0\.0\.1:([1-9][0-9]{3,4})", mapping)
    require(
        match
        and match[1] != previous
        and f.port.is_file()
        and f.port.read_bytes() == (match[1] + "\n").encode(),
        "launch did not store its published SSH port",
    )


def port_record(f, event, fault, result, old):
    if event == "resource store-ssh-port":
        if fault != "barrier":
            require(
                result.returncode == 0
                and "Warning: could not store local SSH port" in result.stdout,
                "failed advisory SSH port write must warn and succeed",
            )
        if fault != "before":
            return published(f, old)
    elif not result.returncode:
        return published(f)
    if old:
        require(f.port.read_text() == old + "\n", "changed previous port before publication")
    else:
        require(not f.port.exists(), "wrote a port record before publication")


def traced(f, command, **settings):
    path = f.case / "events.live"
    path.write_text("")
    with f.settings(LIFECYCLE_EVENTS=path, **settings):
        result = f.capture(
            f.cli, command, barrier=settings.get("LIFECYCLE_FAULT_MODE") == "barrier"
        )
    # Detached services can keep writing the live file.
    data = path.read_bytes()
    (f.case / "events").write_bytes(data)
    return result, data.decode().splitlines()


def same_event(events, point, event):
    require(
        0 < point <= len(events) and events[point - 1] == event,
        "fault missed the intended operation",
    )


def survivors(f, phase):
    networks = f.run(
        "podman", "network", "inspect", f.internal, f.external, "--format", "{{.ID}}"
    ).stdout
    generation = f.filesystem(f.generation)
    (f.case / ("networks-" + phase)).write_bytes(networks)
    (f.case / ("generation-" + phase)).write_bytes(generation)
    return identifier(f, f.dev), identifier(f, f.proxy), networks, generation


def no_removal(events):
    require(
        not any(
            e.startswith(("resource stop", "resource remove", "resource rollback")) for e in events
        ),
        "resume removed or stopped survivors",
    )


def interrupted(f, command, policy, point, fault, event):
    contract = CONTRACTS[command]
    launch = contract == "launch"
    resume = policy in ("resume", "git-relay-resume")
    baseline(f, contract, policy)
    mismatch = policy in ("git-relay-remote-only", "git-relay-receipt-only")
    if mismatch:
        original = relay.registration_state(f)
    old = f.port.read_text().strip() if policy == "resume" else ""
    existing = f.exists("volume", f.volume)
    if resume:
        before = survivors(f, "before")
    result, events = traced(f, command, LIFECYCLE_FAULT_AT=point, LIFECYCLE_FAULT_MODE=fault)
    same_event(events, point, event)
    if (
        policy == "git-relay"
        and fault != "after"
        and event.startswith("resource remove container ")
    ):
        relay.registration(f)
        require("resource git-clean" not in events, "review cleanup followed failed removal")
    if launch and policy in ("false", "none", "resume"):
        port_record(f, event, fault, result, old)
    observe_fault(
        f, "interrupted", "readiness", policy == "git-relay-resume" or event == "resource start"
    )
    handled = result.returncode != 0 and fault != "barrier"
    recovery = "stop" if launch else command
    if launch and policy.startswith("git-relay"):
        if policy == "git-relay-new":
            if handled or fault == "barrier" and event == "resource unpublished-clone":
                relay.absent(f)
            if fault == "barrier" and event == "resource review-remote-creation":
                relay.registration(f)
                recovery = "--clean"
        else:
            relay.retained(f)
            if policy == "git-relay-resume":
                relay.repositories(f)
            elif mismatch:
                if handled:
                    require(
                        relay.registration_state(f) == original, "rollback changed host Git state"
                    )
            elif policy == "git-relay-existing" or handled:
                relay.registration(f, policy == "git-relay-existing")
    if not launch:
        partial_cleanup(f, contract, policy)
    else:
        if existing:
            f.marker("keep")
        if resume:
            require(
                before == survivors(f, "after"),
                "interrupted resume changed survivors or credentials",
            )
            no_removal(events)
            if not result.returncode:
                service(f)
        elif not result.returncode or event == "resource store-ssh-port":
            service(f)
        elif handled:
            f.absent("container", f.dev, f.proxy)
            f.absent("network", *f.networks)
            require(
                not f.generation.exists()
                and not (f.state / "forwarding").exists()
                and not any(f.state.glob(".ssh-generation.*")),
                "handled failure left credentials or forwarding",
            )
    if launch and handled and not existing:
        f.absent("volume", f.volume)
    if policy == "git-relay-resume":
        retry_result = f.capture(f.cli, "up")
        if not retry_result.returncode:
            require(identifier(f, f.dev) == before[0], "retry replaced development survivor")
            relay.resumed(f)
        else:
            require("jailbox stop" in retry_result.stdout, "retry lacked recovery guidance")
        relay.resume_state(f)
    f.expect(recovery)
    if policy == "git-relay-resume":
        relay.resume_state(f)
    if policy == "git-relay-new" and recovery == "--clean":
        relay.absent(f)
    require(not os.path.lexists(f.state / "forwarding"), "recovery left forwarding state")
    if launch and policy in (
        "new-ephemeral",
        "home-setup",
        "git-relay-new",
        "git-relay-existing",
        "git-relay-repair",
        "git-relay-remote-only",
        "git-relay-receipt-only",
    ):
        f.absent("volume", f.volume)
    if not launch:
        cleanup(f, contract, policy)
        if policy == "git-relay":
            relay.absent(f)
    f.expect("up")
    service(f)
    if policy == "home-setup" or contract == "reset":
        setup_marker(f)
    if policy.startswith("git-relay"):
        relay.ready(f)
        if launch and policy != "git-relay-new":
            relay.retained(f)
    keep = existing if launch else contract == "stop" and policy == "false"
    f.marker("keep" if keep else "new" if launch else "delete")
    observe(f, "recovered", "running", "allow", "readiness")


def sweep(f, job):
    command, policy = job.command, job.policy
    contract = CONTRACTS[command]
    with f.record(job.discovery):
        baseline(f, contract, policy)
        if policy == "git-relay-resume":
            dev = identifier(f, f.dev)
        result, events = traced(f, command)
        require(not result.returncode, f"discovery failed: {result.stdout}")
        require_trace(command, policy, events)
        if policy == "home-setup":
            setup_marker(f)
        if policy == "git-relay-resume":
            require(identifier(f, f.dev) == dev, "resume replaced development container")
            relay.resumed(f)
        elif policy == "git-relay":
            relay.absent(f)
        elif policy.startswith("git-relay"):
            relay.ready(f)
            if policy != "git-relay-new":
                relay.retained(f)
        if contract == "launch" and policy in ("false", "none", "resume"):
            published(f)
        cases = list(job.interruptions(events))
        if cases:
            append(f.log / "expected-faults", "\n".join(key for key, _, _ in cases))
    for key, point, fault in cases:
        with f.record(key):
            interrupted(f, command, policy, point, fault, events[point - 1])
