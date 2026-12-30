"""Constructed-state refusal, repair, convergence and attachment damage."""

import re
import time
from pathlib import Path

from health_variants import damaged
from .contracts import CONTRACTS, REPRESENTATIVES
from .observe import HEALTH, cleanup, compare, images, observe, service, snapshot
from .processes import append, require


def health(f):
    def boundary(phase):
        append(f.case / "health-times", f"{variant}|{phase}|{time.time()}")

    for variant in HEALTH:
        phase = "health-" + variant
        boundary("setup")
        f.construct(
            phase, "egress" if variant in ("proxy", "upstream") else "plain", "false", "false"
        )
        boundary("damage")
        if variant in ("ssh", "proxy"):
            f.podman("kill", "--signal", "STOP", f.dev if variant == "ssh" else f.proxy)
        elif variant != "upstream":
            original = f.podman(
                "container",
                "inspect",
                f.dev,
                "--format",
                r'{{range .Config.CreateCommand}}{{printf "%s\n" .}}{{end}}',
            ).splitlines()
            require(
                Path(original[0]).name == "podman" and original[1] == "run",
                "unexpected fixture creation argv",
            )
            args = damaged(original[2:], variant, f.project, f.fixture / "socket-source")
            f.podman("rm", "-f", f.dev)
            receipt = f.generation / "container-id"
            receipt.unlink(missing_ok=True)
            f.podman("run", *args)
            receipt.chmod(0o600)
        boundary("observe")
        observe(f, phase, "running", "allow" if variant == "upstream" else "refuse", snapshots=True)
        if variant != "upstream":
            require(
                "jailbox stop" in (f.case / (phase + ".connection.stderr")).read_text(),
                "health failure lacks recovery",
            )
            boundary("stop")
            f.expect("stop")
            boundary("relaunch")
            f.expect("up")
            f.marker("keep")
            boundary("verify")
            observe(f, phase + "-recovered", "running", "allow", snapshots=True)
        boundary("end")


def identifier(f, name):
    return f.podman("container", "inspect", name, "--format", "{{.Id}}")


def labels(f, phase):
    value = f.run("podman", "volume", "inspect", f.volume, "--format", "{{json .Labels}}").stdout
    (f.case / ("home-labels-" + phase)).write_bytes(value)
    return value


def repair(f, row, command):
    before = snapshot(f)
    (f.case / "before").write_bytes(before)
    result = f.expect(command, False)
    after = snapshot(f)
    (f.case / "after").write_bytes(after)
    require(before == after, "compatibility refusal mutated pre-existing state")
    if row.recovery == "reset":
        require(
            re.search(
                "Save needed home files first.*run 'jailbox reset'.*preserves the sandbox Git clone",
                result.stdout,
            )
            and "permanently" in result.stdout,
            "missing reset recovery or deletion warning",
        )
    else:
        require("jailbox stop" in result.stdout, "missing stop recovery")
        if row.policy == "true" and row.key.startswith("home-"):
            require(
                re.search("orphan.*ephemeral|ephemeral.*orphan", result.stdout, re.I),
                "missing ephemeral-orphan diagnosis",
            )
    f.expect(row.recovery)


def converge(f, row, command):
    ids = {name: identifier(f, name) for name in (f.dev, f.proxy) if f.exists("container", name)}

    def launch():
        if f.generation.is_dir():
            compare(f, "generation", lambda: f.filesystem(f.generation), lambda: f.expect(command))
        else:
            f.expect(command)

    if row.attachment == "allow":
        compare(f, "noop", lambda: snapshot(f), launch)
    else:
        launch()
    for name, value in ids.items():
        require(identifier(f, name) == value, f"convergence replaced {name}")


def run_row(f, row, command, selected):
    contract = CONTRACTS[command]
    representative = REPRESENTATIVES.get(row.key, row.key)
    if contract == "launch" and representative != row.key:
        require(
            (representative, command) in selected,
            "required recovery representative is not selected",
        )
    f.construct(row.key, row.mode, row.policy, row.requested)
    initial = labels(f, "before") if f.exists("volume", f.volume) else None
    if contract == "launch" and row.retained == "keep":
        require(initial is not None, "retained-home recovery requires initial home labels")
    observe(f, "initial", row.status, row.attachment, row=row.key, command=command)
    if contract != "launch":
        extra = f.exists("network", f.extra)

        def remove():
            f.expect(command)
            cleanup(f, contract, row.policy)
            if extra:
                f.present("network", f.extra)

        if contract == "clean":
            (f.case / "images-before").write_bytes(images(f))
            remove()
        else:
            compare(f, "images", lambda: images(f), remove)
        if contract == "stop":
            observe(f, "stopped", row.stopped, "refuse", row=row.key, command=command)
        else:
            observe(f, "cleaned", "absent", "refuse", row=row.key, command=command)
        f.expect(command)
        return
    if row.up == "refuse":
        repair(f, row, command)
        if representative != row.key:
            cleanup(f, "stop", row.policy)
            require(labels(f, "after") == initial, "repair rewrote home metadata")
            observe(f, "repaired", row.stopped, "refuse")
            append(f.log / "recovery-coverage", f"{f.case.name}|{representative}.{command}")
            return
        f.expect(command)
    else:
        converge(f, row, command)
    service(f, collision=row.key == "collision-fallback")
    f.marker(row.retained)
    if row.key in ("running", "stopped", "networks-only"):
        require(
            f.ssh(f.dev, "git config --global --list").stdout == b"user.name=Retained\n",
            "launch changed a retained Git preference or restored deleted email",
        )
    if row.key == "mode-and-digest":
        f.ssh(f.dev, 'test ! -e "$HOME/.gitconfig"')
    if row.retained == "keep":
        require(labels(f, "after") == initial, "reuse rewrote home metadata")
    if row.key == "client-preferences":
        for client in ("curl", "wget"):
            result = f.ssh(f.dev, f'cat "$HOME/.{client}rc"')
            require(
                result.stdout == f"# user {client} preference\n".encode(),
                f"changed {client} preferences",
            )
    observe(f, "recovered", "running", "allow", row=row.key, command=command)
    if row.key == "running":
        health(f)
