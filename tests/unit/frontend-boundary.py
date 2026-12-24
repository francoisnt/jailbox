from pathlib import Path
import sys
import unittest
import shutil

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from tool_case import Tools, ROOT

GO = [
    'exec.Command("podman", "ps")',
    'os.ReadFile("host/core/entry.sh")',
    'os.Stat("jailbox/projects/id")',
]
SHELL = [
    "configure_network",
    "configure_network() { :; }",
    "DEV_IMAGE=bad",
    "declare -g DEV_IMAGE=unexpected",
    'declare -g "DEV_IMAGE=unexpected"',
    "printf -v SSH_CONFIG %s /tmp/private",
    'printf -v "SSH_CONFIG" %s /tmp/private',
    "bad() { NETWORK_STATE[proxy_url]=unexpected; }",
    'printf "%s" "$SSH_CONFIG"',
    'cat "$HOME/.local/state/jailbox/projects/id/ssh-generation/ssh_config"',
    "podman ps",
    '"podman" ps',
    "if podman ps; then :; fi",
    "env podman ps",
    "source host/core/configuration/load.sh",
]


class Boundary(Tools):
    def test_private_symbols(self):
        self.copy("src/go.mod")
        for folder in ("src/internal/configapi", "src/host"):
            shutil.copytree(ROOT / folder, self.project / folder)

        def check(error=None):
            result = self.command(
                sys.executable,
                ROOT / "scripts/check-frontend-boundary.py",
                self.project / "src",
                status=None if error else 0,
            )
            if error:
                self.assertIn(error.encode(), result.stdout + result.stderr)
                self.assertNotIn(b"Traceback", result.stderr)

        check()
        for suffix, examples in [("go", GO), ("sh", SHELL)]:
            if suffix == "sh":
                self.put(
                    "src/host/core/fixture.sh",
                    'configure_network() { :; }\nSSH_CONFIG=""\ndeclare -A NETWORK_STATE\n',
                )
            for example in examples:
                path = self.put("src/host/frontend/violation." + suffix, example + "\n")
                check("private core")
            path.unlink()
        for literal in (
            "printf '%s' 'DEV_IMAGE=literal' 'SSH_CONFIG' 'NETWORK_STATE[key]=literal'",
            'printf "%s" "Install the command podman before launching"',
        ):
            path = self.put("src/host/frontend/violation.sh", literal + "\n")
            check()
        path.write_text("FUTURE_PRIVATE[key]=bad\n")
        for declaration in ("declare -A FUTURE_PRIVATE", "declare -r -A FUTURE_PRIVATE=()"):
            future = self.put("src/host/core/future.sh", declaration + "\n")
            check("private core reference: FUTURE_PRIVATE")
        future.unlink()
        path.unlink()
        (self.project / "src/internal/configapi/api.go").unlink()
        check("missing public declarations")


if __name__ == "__main__":
    unittest.main()
