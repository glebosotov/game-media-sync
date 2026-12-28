"""Exercise the actual CLI with Decky's directories redirected to a fixture."""

import logging
import os
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch


class PluginTest(unittest.IsolatedAsyncioTestCase):
    async def test_sync(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            decky = SimpleNamespace(
                DECKY_PLUGIN_RUNTIME_DIR=root / "runtime",
                DECKY_PLUGIN_SETTINGS_DIR=root / "settings",
                logger=logging.getLogger(),
            )
            with (
                patch.dict(sys.modules, decky=decky),
                patch.dict(os.environ, STEAM_DIR=tmp),
            ):
                import main

                main.BINARY = Path("build/gmedia").resolve()
                (root / "config").mkdir()
                (root / "config/loginusers.vdf").write_text(
                    '"users" { "1" { "MostRecent" "1" } }'
                )
                plugin = main.Plugin()
                await plugin._main()
                settings = await plugin.save_settings(
                    {"serverUrl": "http://localhost", "apiKey": "test"}
                )
                self.assertTrue(settings["hasApiKey"])
                self.assertNotIn("apiKey", settings)
                self.assertEqual(main.SETTINGS.stat().st_mode & 0o777, 0o600)
                await plugin.start_sync("all")
                await plugin.task
                state = await plugin.get_run_state()
                self.assertEqual(state["phase"], "complete", state["lastError"])
                self.assertEqual(len(state["lastResult"]["summaries"]), 2)
                self.assertEqual(state["lastResult"]["scan"]["clips"]["new"], 0)
                await plugin._unload()


if __name__ == "__main__":
    unittest.main()
