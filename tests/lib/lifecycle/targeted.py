"""Failures with special survivor and recovery expectations."""

import re
from .contracts import CONTRACTS
from . import filesystem
from .faults import baseline, no_removal, observe_fault, same_event, traced
from .observe import cleanup, compare, observe, service, snapshot
from .processes import require
from .rows import identifier


def reports_state(message, name, state):
    return any(
        {name, state} <= set(re.findall("[a-zA-Z0-9_-]+", line)) for line in message.splitlines()
    )


def recover(f, result, policy=None):
    require("jailbox stop" in result.stdout, "missing explicit recovery")
    f.expect("stop")
    if policy:
        cleanup(f, "stop", policy)
    f.expect("up")
    service(f)
    f.marker("delete" if policy == "true" else "keep")
    observe(f, "recovered", "running", "allow")


def failed_resume(f, policy, missing):
    f.construct("stopped-ephemeral", "egress", policy, policy)
    if missing:
        f.podman("rm", "-f", f.proxy)
    dev = identifier(f, f.dev)
    proxy = None if missing else identifier(f, f.proxy)
    before = f.filesystem(f.generation)
    (f.case / "generation-before").write_bytes(before)
    result, events = traced(f, "up", LIFECYCLE_FAIL_SSH="true")
    require(
        result.returncode and "resource development-start" in events,
        "expected readiness failure after survivor start",
    )
    no_removal(events)
    require(identifier(f, f.dev) == dev, "failed resume replaced survivor")
    after = f.filesystem(f.generation)
    (f.case / "generation-after").write_bytes(after)
    require(before == after, "failed resume changed SSH generation")
    f.present("container", f.proxy)
    if missing:
        require("Retained dependency" in result.stdout, "missing retained dependency diagnosis")
    else:
        require(identifier(f, f.proxy) == proxy, "failed resume replaced proxy")
    state = f.podman("container", "inspect", f.dev, "--format", "{{.State.Status}}")
    require(
        reports_state(result.stdout, f.dev, state), "diagnosis differs from final observed state"
    )
    f.marker("keep")
    observe_fault(f, "failed-resume")
    recover(f, result, policy)


def removal(f):
    baseline(f, "launch", "false")
    result, events = traced(f, "up")
    event = "resource development-container"
    require(
        not result.returncode and events.count(event) == 1,
        "expected one successful development creation",
    )
    point = events.index(event) + 1
    (f.case / "events").rename(f.case / "reference")
    baseline(f, "launch", "false")
    result, events = traced(
        f,
        "up",
        LIFECYCLE_FAULT_AT=point,
        LIFECYCLE_FAULT_MODE="after",
        LIFECYCLE_FAIL_REMOVE="true",
    )
    require(result.returncode, "creation failure succeeded")
    same_event(events, point, event)
    f.present("container", f.dev, f.proxy)
    f.present("network", f.internal, f.external)
    require(
        (f.generation / "key").is_file() and (f.generation / "container-id").is_file(),
        "failed removal lost credentials",
    )
    require("cleanup could not remove" in result.stdout, "missing incomplete-cleanup diagnosis")
    f.marker("keep")
    observe_fault(f, "failed-cleanup")
    f.expect("stop")
    f.expect("up")
    service(f)
    f.marker("keep")
    observe(f, "recovered", "running", "allow")


def dependency(f, key):
    f.construct(key, "egress", "false", "false")
    proxy = identifier(f, f.proxy) if f.exists("container", f.proxy) else None

    def networks():
        return b"".join(
            f.run("podman", "network", "inspect", name).stdout for name in (f.internal, f.external)
        )

    def material():
        return filesystem.snapshot([f.state], contents_only=True)

    def launch():
        with f.settings(LIFECYCLE_FAIL_SSH="true"):
            result = f.expect("up", False)
        f.absent("container", f.dev)
        require(not f.generation.exists(), "failed new generation retained credentials")
        if proxy:
            require(identifier(f, f.proxy) == proxy, "rollback replaced proxy")
        else:
            f.absent("container", f.proxy)
        return result

    result = compare(f, "networks", networks, lambda: compare(f, "material", material, launch))
    f.marker("keep")
    observe(f, "failed-create", "stopped", "refuse")
    recover(f, result)


def inspection(f, policy, command):
    contract = CONTRACTS[command]
    f.construct("running", "egress", policy, policy)
    before = snapshot(f)
    (f.case / "inspection-before").write_bytes(before)
    events = f.case / "events.live"
    events.touch()
    with f.settings(LIFECYCLE_FAIL_HOME_INSPECT=f.volume, LIFECYCLE_EVENTS=events):
        observe(f, "inspection-error", "running", "refuse")
        result = f.expect(command, contract == "clean")
        if contract != "clean":
            require(not events.read_bytes(), "inspection failure attempted lifecycle mutation")
            after = snapshot(f)
            (f.case / "inspection-after").write_bytes(after)
            require(before == after, "inspection failure changed existing state")
            require(
                re.search("inspect.*retention|retention.*inspect", result.stdout, re.I),
                "missing inspection diagnosis",
            )
            require(
                not re.search("jailbox (stop|reset|--clean)", result.stdout),
                "inspection error recommended destructive recovery",
            )
    if contract != "clean":
        f.expect(command)
    if contract != "launch":
        cleanup(f, contract, policy)
    f.expect("up")
    service(f)
    f.marker(
        "keep" if contract == "launch" or contract == "stop" and policy == "false" else "delete"
    )
    observe(f, "recovered", "running", "allow")
