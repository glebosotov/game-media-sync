"""Cross-compile the CLI and package only the files needed by Decky."""

import os
import subprocess
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile

root = Path(__file__).resolve().parents[1]
out = root / "build/decky"
out.mkdir(parents=True, exist_ok=True)
binary = out / "gmedia"
archive = out / "game-media-sync-decky.zip"

subprocess.run(["pnpm", "install", "--frozen-lockfile"], cwd=root / "decky", check=True)
subprocess.run(["pnpm", "run", "build"], cwd=root / "decky", check=True)
subprocess.run(
    ["go", "build", "-trimpath", "-ldflags=-s -w", "-o", binary, "."],
    cwd=root,
    check=True,
    env=dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0"),
)
binary.chmod(0o755)
with ZipFile(archive, "w", ZIP_DEFLATED) as z:
    for name in ("plugin.json", "package.json", "main.py", "dist/index.js"):
        z.write(root / "decky" / name, "game-media-sync/" + name)
    for name in ("LICENSE.md", "README.md"):
        z.write(root / name, "game-media-sync/" + name)
    z.write(binary, "game-media-sync/bin/gmedia")

with ZipFile(archive) as z:
    assert z.testzip() is None
    with z.open("game-media-sync/bin/gmedia") as f:
        header = f.read(20)
        assert header[:5] == b"\x7fELF\x02" and header[18:20] == b"\x3e\x00"
print(archive)
