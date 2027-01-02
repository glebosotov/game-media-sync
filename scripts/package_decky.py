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
    ["go", "build", "-tags=decky", "-trimpath", "-ldflags=-s -w", "-o", binary, "."],
    cwd=root,
    check=True,
    env=dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0"),
)
binary.chmod(0o755)
# Collect licenses from the modules actually linked into the Linux binary.
modules = subprocess.check_output(
    [
        "go",
        "list",
        "-tags=decky",
        "-deps",
        "-f",
        "{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}",
        ".",
    ],
    cwd=root,
    env=dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0"),
    text=True,
)
sources = {
    name: Path(path)
    for name, path in (line.split(" ", 1) for line in modules.splitlines() if line)
}
sources["Go"] = Path(
    subprocess.check_output(["go", "env", "GOROOT"], text=True).strip()
)
# Some Nix distributions omit GOROOT/LICENSE. The Go Authors' BSD
# license in x/crypto is identical to the toolchain's license.
if not (sources["Go"] / "LICENSE").is_file():
    sources["Go"] = sources["golang.org/x/crypto"]
for name in ("@decky/api", "react-icons"):
    sources[name] = root / "decky/node_modules" / name
notices = []
for name, folder in sorted(sources.items()):
    license_path = next(
        (
            folder / n
            for n in ("LICENSE", "LICENCE", "LICENSE.md", "LICENSE.txt")
            if (folder / n).is_file()
        ),
        None,
    )
    if not license_path:
        raise RuntimeError(f"No license found for {name}")
    notices.append(name + "\n" + license_path.read_text())
with ZipFile(archive, "w", ZIP_DEFLATED) as z:
    z.writestr("game-media-sync/THIRD_PARTY_NOTICES.txt", "\n\n".join(notices))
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
