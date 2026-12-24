from pathlib import Path
import runpy

lib = Path(__file__).resolve().parents[1] / "lib"
runpy.run_path(str(lib / "check-schema-consumer.py"), run_name="__main__")
