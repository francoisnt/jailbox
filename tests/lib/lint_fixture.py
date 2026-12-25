from tool_case import Tools

BASH = "#!/bin/bash\ntrue\n"
BROKEN = '#!/bin/bash\nvalue="two words"\necho $value\n'


class Lint(Tools):
    def setUp(self):
        super().setUp()
        self.copy("scripts/lint.py", "scripts/lib/shell_syntax.py")
        self.calls = self.root / "calls"
        self.env["LINT_INVOCATIONS"] = str(self.calls)
        self.install("shellcheck", "lint-shellcheck.py")
        for folder in ("tests", "src/host", "src/container/runtime/bin"):
            (self.project / folder).mkdir(parents=True, exist_ok=True)

    def lint(self, *args, record=False, success=True):
        env = {"PATH": self.path} if record else {}
        result = self.script("lint", *args, status=0 if success else None, **env)
        return (result.stdout + result.stderr).decode()
