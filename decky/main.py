"""Decky owns settings and task lifecycle. The bundled CLI handles media."""

import asyncio
import json
import os
from datetime import datetime
from pathlib import Path
from tempfile import NamedTemporaryFile
from urllib.parse import urlsplit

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
            "provider": cfg.get("provider", "immich"),
            "enteApi": cfg.get("ente_api", ""),
            "enteStorage": cfg.get("ente_storage", ""),
            "enteTags": cfg.get("ente_tags", ""),
            "hasEnteLink": bool(cfg.get("ente_link")),
            "serverUrl": cfg.get("server_url", ""),
            "hasApiKey": bool(cfg.get("api_key")),
            "exiftoolPath": cfg.get("exiftool_path", ""),
        }

    async def save_settings(self, payload):
        cfg = settings()
        if self.state["running"]:
            raise ValueError("Wait for the current sync to finish")
        provider = payload.get("provider", cfg.get("provider", "immich"))
        if provider not in ("immich", "ente"):
            raise ValueError("Unknown provider")
        cfg["provider"] = provider
        if payload.get("clearEnteLink"):
            cfg.pop("ente_link", None)
        if provider == "ente":
            api = payload.get("enteApi", cfg.get("ente_api", "")).strip()
            storage = payload.get("enteStorage", cfg.get("ente_storage", "")).strip()
            if api and not storage:
                raise ValueError("Set self-hosted storage origins in Advanced")
            for origin in ([api] if api else []) + (
                storage.split(",") if storage else []
            ):
                try:
                    parsed = urlsplit(origin.strip())
                    valid = (
                        parsed.scheme == "https"
                        and parsed.hostname
                        and parsed.username is None
                        and parsed.path in ("", "/")
                        and not parsed.query
                        and not parsed.fragment
                        and "?" not in origin
                        and "#" not in origin
                    )
                except ValueError:
                    valid = False
                if not valid:
                    raise ValueError("Enter HTTPS API and storage origins")
            link = payload.get("enteLink", "").strip()
            if link:
                if (
                    not link.startswith("https://")
                    or "/?t=" not in link
                    or "#" not in link
                    or len(link) > 1024
                ):
                    raise ValueError("Invalid Ente Collect link")
                if not api and not link.lower().startswith(
                    ("https://albums.ente.com/?t=", "https://albums.ente.io/?t=")
                ):
                    raise ValueError("Set the self-hosted API URL for this link")
                cfg["ente_link"] = link
            elif api != cfg.get("ente_api") and cfg.get("ente_link"):
                raise ValueError("Enter the Collect link again for the new API")
            cfg.update(
                ente_api=api,
                ente_storage=storage,
                ente_tags=payload.get("enteTags", "").strip(),
            )
        if (
            cfg.get("api_key")
            and "serverUrl" in payload
            and payload["serverUrl"].strip() != cfg.get("server_url")
            and not payload.get("clearApiKey")
            and not (payload.get("apiKey") or "").strip()
        ):
            raise ValueError("Enter the Immich API key again for the new server")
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
        provider = cfg.get("provider", "immich")
        env = {
            k: v
            for k, v in os.environ.items()
            if not k.startswith(("IMMICH_", "ENTE_"))
        }
        env.update(
            DECKY_PLUGIN_RUNTIME_DIR=str(RUNTIME),
            GMEDIA_PROVIDER=provider,
            STEAM_PLATFORM="SteamDeck",
            EXIFTOOL_PATH=cfg.get("exiftool_path") or os.getenv("EXIFTOOL_PATH", ""),
        )
        link = None
        local = (
            args[0] == "dependencies" or "--scan" in args or "--initial-sync" in args
        )
        if not local and provider == "ente":
            env.update(
                ENTE_API_URL=cfg["ente_api"],
                ENTE_STORAGE_ORIGINS=cfg["ente_storage"],
                ENTE_TAGS=cfg.get("ente_tags", ""),
                ENTE_LINK_FILE="-",
            )
            link = cfg.get("ente_link", "").encode()
            if not link:
                raise ValueError("Save an Ente Collect link first")
        elif not local:
            env.update(
                IMMICH_SERVER_URL=cfg.get("server_url", ""),
                IMMICH_API_KEY=cfg.get("api_key", ""),
            )
        proc = await asyncio.create_subprocess_exec(
            BINARY,
            *args,
            "--json",
            cwd=RUNTIME,
            env=env,
            stdin=asyncio.subprocess.PIPE if link else asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.STDOUT,
        )
        result = None
        error = "gmedia exited without a result"
        try:
            if link:
                proc.stdin.write(link)
                proc.stdin.close()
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

    async def initialize_history(self, policy):
        if self.state["running"]:
            raise ValueError("Wait for the current sync to finish")
        if policy not in ("all", "new"):
            raise ValueError("Invalid history selection")
        current = await self.scan()
        for bucket, cmd in COMMANDS.items():
            if not current[bucket]["initialized"]:
                await self._cli(cmd, "--initial-sync", policy)
        return await self.scan()

    async def get_run_state(self):
        return self.state

    async def start_sync(self, mode="all", recheck=False):
        if mode != "all" and mode not in COMMANDS:
            raise ValueError("Invalid sync mode")
        if not self.state["running"]:
            self.state = run_state(mode)
            self.task = asyncio.create_task(self._sync(mode, recheck))
        return self.state

    async def _sync(self, mode, recheck):
        try:
            summaries = [
                await self._cli(cmd, *(["--recheck"] if recheck else []))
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
