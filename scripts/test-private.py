"""Run local Go integration tests without copying them into public packages."""
import json
import os
import re
from pathlib import Path
import subprocess
import tempfile

root = Path(__file__).resolve().parents[1]
private = root / ".private-tests"
overlay = {}
for source in private.glob("internal/**/*_test.go"):
    target = root / source.relative_to(private)
    if target.exists():
        raise SystemExit(f"Refusing to replace a public test: {target}")
    overlay[str(target)] = str(source)
if not overlay or not (root / "skills").is_dir():
    raise SystemExit("Place local tests under .private-tests/internal/ and fixtures under skills/ first.")

# Some private helpers spawn Go with GOTOOLCHAIN=local. Resolve their
# minimum toolchain before the tests run and expose it to child processes.
def minimum_go(module):
    match = re.search(r"^go (\d+\.\d+(?:\.\d+)?)\s*$", module.read_text(), re.M)
    return tuple(map(int, match[1].split("."))) if match else (0,)


modules = [root / "go.mod", *(root / "skills").glob("*/tools/*/go.mod")]
required = max(modules, key=minimum_go)
goroot = subprocess.check_output(
    ["go", "env", "GOROOT"], cwd=required.parent, text=True
).strip()
env = dict(os.environ, PATH=str(Path(goroot) / "bin") + os.pathsep + os.environ["PATH"])

with tempfile.TemporaryDirectory() as tmp:
    path = Path(tmp) / "overlay.json"
    path.write_text(json.dumps({"Replace": overlay}))
    packages = sorted({"./" + str(Path(p).parent.relative_to(root)) for p in overlay})
    result = subprocess.run(
        ["go", "test", "-overlay", str(path), "-count=1", *packages, "./skills/..."],
        cwd=root, env=env,
    )
    raise SystemExit(result.returncode)
