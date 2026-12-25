"""Copy the runner and its imports into an isolated checkout."""

from pathlib import Path
import shutil

ROOT = Path(__file__).resolve().parents[2]


def copy_runner(root, *extras):
    modules = (
        "workers",
        "worker_resources",
        "runner_log",
        "run-suite",
        "image_stages",
        "gates",
        "portable",
    )
    for name in ("tests/run", *(f"tests/lib/{module}.py" for module in modules), *extras):
        target = root / name
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy(ROOT / name, target)
