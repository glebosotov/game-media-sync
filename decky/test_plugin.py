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
                with self.assertRaises(ValueError):
                    await plugin.save_settings(
                        {"serverUrl": "https://other.example.org", "apiKey": "  "}
                    )
                self.assertEqual(
                    (await plugin.get_settings())["serverUrl"], "http://localhost"
                )
                self.assertNotIn("apiKey", settings)
                self.assertEqual(main.SETTINGS.stat().st_mode & 0o777, 0o600)
                await plugin.initialize_history("new")
                await plugin.start_sync("all")
                await plugin.task
                state = await plugin.get_run_state()
                self.assertEqual(state["phase"], "complete", state["lastError"])
                self.assertEqual(len(state["lastResult"]["summaries"]), 2)
                self.assertEqual(state["lastResult"]["scan"]["clips"]["new"], 0)
                link = "https://share.example.org/?t=SAMPLE1234#" + "1" * 32
                with self.assertRaises(ValueError):
                    await plugin.save_settings({"provider": "ente", "enteLink": link})
                cloud = link.replace("share.example.org", "albums.ente.com")
                saved = await plugin.save_settings(
                    {"provider": "ente", "enteLink": cloud}
                )
                self.assertTrue(saved["hasEnteLink"])
                self.assertNotIn(cloud, str(saved))
                saved = await plugin.save_settings(
                    {
                        "provider": "ente",
                        "enteApi": "https://api.example.org",
                        "enteStorage": "https://objects.example.org",
                        "enteLink": link,
                    }
                )
                self.assertTrue(saved["hasEnteLink"])
                self.assertNotIn(link, str(saved))
                scan = await plugin.scan()
                self.assertEqual(scan["screenshots"]["new"], 0)
                self.assertIn("ffprobe", scan["dependencies"])
                self.assertTrue(scan["clips"]["initialized"])
                self.assertTrue(scan["screenshots"]["initialized"])
                await plugin.initialize_history("all")
                with self.assertRaises(ValueError):
                    await plugin.save_settings({"enteApi": "https://other.example.org"})
                await plugin.start_sync("all")
                await plugin.task
                self.assertEqual((await plugin.get_run_state())["phase"], "complete")
                saved = await plugin.save_settings({"clearEnteLink": True})
                self.assertFalse(saved["hasEnteLink"])
                saved = await plugin.save_settings({"provider": "immich"})
                self.assertTrue((await plugin.scan())["screenshots"]["initialized"])
                self.assertTrue(saved["hasApiKey"])
                self.assertEqual(saved["serverUrl"], "http://localhost")
                await plugin._unload()


if __name__ == "__main__":
    unittest.main()
