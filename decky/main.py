"""Decky owns settings and task lifecycle. The bundled CLI handles media."""

import asyncio
import json
import os
from datetime import datetime
from pathlib import Path
from tempfile import NamedTemporaryFile

import decky

BINARY = Path(__file__).resolve().parent / "bin/gmedia"
SETTINGS = Path(decky.DECKY_PLUGIN_SETTINGS_DIR) / "settings.json"
RUNTIME = Path(decky.DECKY_PLUGIN_RUNTIME_DIR)
COMMANDS = {"screenshots": "steam", "clips": "steam-clips"}


def settings():
    return json.loads(SETTINGS.read_text()) if SETTINGS.exists() else {}


def run_state(mode=""):
    return {
        "running": bool(mode),
        "phase": "starting" if mode else "idle",
        "progress": 0,
        "current": 0,
        "total": 0,
        "filename": "",
        "lastError": "",
        "lastResult": None,
        "startedAt": datetime.now().isoformat() if mode else "",
        "finishedAt": "",
        "mode": mode,
    }


class Plugin:
    async def _main(self):
        SETTINGS.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
        SETTINGS.parent.chmod(0o700)
        RUNTIME.mkdir(parents=True, exist_ok=True)
        if not os.access(BINARY, os.X_OK):
            BINARY.chmod(0o755)
        self.task = None
        self.state = run_state()

    async def _unload(self):
        if self.task and not self.task.done():
            self.task.cancel()
            await asyncio.gather(self.task, return_exceptions=True)

    async def get_settings(self):
        cfg = settings()
        return {
            "serverUrl": cfg.get("server_url", ""),
            "hasApiKey": bool(cfg.get("api_key")),
            "exiftoolPath": cfg.get("exiftool_path", ""),
        }

    async def save_settings(self, payload):
        cfg = settings()
        for field, key in [
            ("serverUrl", "server_url"),
            ("exiftoolPath", "exiftool_path"),
        ]:
            if field in payload:
                cfg[key] = payload[field].strip()
        if payload.get("clearApiKey"):
            cfg["api_key"] = ""
        elif payload.get("apiKey"):
            cfg["api_key"] = payload["apiKey"].strip()
        with NamedTemporaryFile("w", dir=SETTINGS.parent, delete=False) as tmp:
            json.dump(cfg, tmp)
        os.replace(tmp.name, SETTINGS)
        return await self.get_settings()

    async def _cli(self, *args):
        cfg = settings()
        env = dict(
            os.environ,
            DECKY_PLUGIN_RUNTIME_DIR=str(RUNTIME),
            IMMICH_SERVER_URL=cfg.get("server_url", ""),
            IMMICH_API_KEY=cfg.get("api_key", ""),
            EXIFTOOL_PATH=cfg.get("exiftool_path") or os.getenv("EXIFTOOL_PATH", ""),
        )
        proc = await asyncio.create_subprocess_exec(
            BINARY,
            *args,
            "--json",
            cwd=RUNTIME,
            env=env,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.STDOUT,
        )
        result = None
        error = "gmedia exited without a result"
        try:
            async for line in proc.stdout:
                try:
                    event = json.loads(line)
                except ValueError:
                    error = line.decode(errors="replace").strip()
                    decky.logger.error(error)
                    continue
                if "phase" in event:
                    self.state.update(event)
                else:
                    result = event
            if await proc.wait() or result is None:
                raise RuntimeError(error)
            return result
        finally:
            if proc.returncode is None:
                proc.terminate()
                await proc.wait()

    async def get_dependency_status(self):
        return await self._cli("dependencies")

    async def scan(self):
        return {
            **{k: await self._cli(cmd, "--scan") for k, cmd in COMMANDS.items()},
            "dependencies": await self.get_dependency_status(),
        }

    async def get_run_state(self):
        return self.state

    async def start_sync(self, mode="all"):
        if mode != "all" and mode not in COMMANDS:
            raise ValueError("Invalid sync mode")
        if not self.state["running"]:
            self.state = run_state(mode)
            self.task = asyncio.create_task(self._sync(mode))
        return self.state

    async def _sync(self, mode):
        try:
            summaries = [
                await self._cli(cmd)
                for k, cmd in COMMANDS.items()
                if mode in ("all", k)
            ]
            result = {"mode": mode, "summaries": summaries, "scan": await self.scan()}
            self.state.update(
                phase="complete", progress=1, filename="", lastResult=result
            )
        except (OSError, ValueError, RuntimeError) as exc:
            self.state.update(phase="error", lastError=str(exc))
        finally:
            self.state.update(running=False, finishedAt=datetime.now().isoformat())
