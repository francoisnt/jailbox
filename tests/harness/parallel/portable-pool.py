from pathlib import Path
import runpy

lib = Path(__file__).resolve().parents[2] / "lib"
runpy.run_path(str(lib / "check-portable-pool.py"), run_name="__main__")
