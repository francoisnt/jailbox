"""Check how the CI watcher tells failures from jobs that never ran."""

from pathlib import Path
import runpy
import unittest

ROOT = Path(__file__).resolve().parents[3]
WATCHER = runpy.run_path(str(ROOT / ".agents/skills/implement/watch_ci.py"))


def job(name, conclusion, runner="runner", steps=True, step="Run portable gate"):
    steps = [{"name": step, "conclusion": conclusion}] if steps else []
    status = "completed" if conclusion else "queued"
    return dict(name=name, status=status, conclusion=conclusion, runner_name=runner, steps=steps)


class Outcomes(unittest.TestCase):
    def poll(self, conclusion, *jobs, workflow="macos-checks.yml"):
        run = dict(id=1, html_url="url", conclusion=conclusion)
        run["status"] = "completed" if conclusion else "in_progress"
        paths = []

        def get(_repo, path):
            paths.append(path)
            return {"jobs": list(jobs)} if path.startswith("runs/") else {"workflow_runs": [run]}

        poll = WATCHER["poll"]
        original = poll.__globals__["get"]
        poll.__globals__["get"] = get
        try:
            state, report = poll("owner/repo", "dev", "sha", workflow)
        finally:
            poll.__globals__["get"] = original
        self.assertTrue(paths[0].startswith(f"workflows/{workflow}/runs?"))
        return state, report

    def test_outcomes(self):
        passed = job("Go version", "success")
        for want, conclusion, mac in (
            ("passed", "success", job("mac", "success")),
            ("failed", "failure", job("mac", "failure")),
            ("unsuccessful", "cancelled", job("mac", "cancelled")),
            ("running", None, job("mac", None, runner="", steps=False)),
        ):
            with self.subTest(want=want):
                state, report = self.poll(conclusion, passed, mac)
                self.assertEqual(state, want)
                self.assertNotIn("never started", report)

    def test_missing_runner_is_not_a_failure(self):
        for conclusion in ("cancelled", "failure"):
            mac = job("mac", conclusion, runner="", steps=False)
            state, report = self.poll("failure", job("Go version", "success"), mac)
            self.assertEqual(state, "unsuccessful")
            self.assertIn("never started: mac", report)
            self.assertEqual(self.poll("failure", job("mac 2", "failure"), mac)[0], "failed")

    def test_only_test_failures_block_on_macos(self):
        for step in ("Resolve Go", "Set up portable test host", "Upload portable logs"):
            with self.subTest(step=step):
                broken = job("mac", "failure", step=step)
                state, report = self.poll("failure", broken)
                self.assertEqual(state, "unsuccessful")
                self.assertIn(f"failed outside the tests: mac [{step}]", report)
                state, _ = self.poll("failure", broken, workflow="pr-checks.yml")
                self.assertEqual(state, "failed")

    def test_macos_test_step_exists(self):
        gates = (ROOT / ".github/workflows/test-gates.yml").read_text()
        self.assertIn(f"      - name: {WATCHER['MACOS_TEST_STEP']}\n", gates)


if __name__ == "__main__":
    unittest.main()
