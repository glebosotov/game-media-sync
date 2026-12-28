# game-media-sync

Sync Steam screenshots and clips, PS5 captures, and Nintendo Switch 2 media to [Immich](https://immich.app/). Use the CLI or install the Decky plugin on Steam Deck.

<img src="img/sync-media-to-immich.webp" alt="Sync media to Immich" width="600">

## Steam Deck

1. [Download the latest Decky ZIP](https://github.com/glebosotov/game-media-sync/releases/latest/download/game-media-sync-decky.zip) and install it through Decky Loader’s Developer settings.
2. Open **Game Media Sync**, enter your Immich server URL and an API key with asset upload permission, then choose **Save Settings**.
3. Choose **Refresh Scan** to check the counts. Sync screenshots, clips, or both.

The ZIP includes the Linux x86-64 executable. Decky supplies Python. FFmpeg must be on Decky's `PATH` to convert clips. ExifTool is optional for Steam metadata. You can set its executable or directory in the plugin.

## CLI

Build with Go 1.24 or newer. Install FFmpeg for clip conversion and WebM/MOV metadata, and ExifTool for images and MP4 metadata.

```sh
git clone https://github.com/glebosotov/game-media-sync.git
cd game-media-sync
go build -o gmedia .
./gmedia steam --scan
```

Scanning needs no Immich credentials. To try a local export first, use a fresh output folder. Existing output files may be replaced.

```sh
./gmedia steam --no-upload --output ./screenshots
```

**Uploads are on by default**, even with `--output`. Copy `.env.example` to `.env` if you don’t already have one, or set these variables in your shell.

```dotenv
IMMICH_SERVER_URL=https://photos.example.com
IMMICH_API_KEY=your-upload-key
```

Use a key with asset upload permission. Run each command from the same working directory to reuse your upload history.

```sh
./gmedia steam
./gmedia steam-clips --output ./clips
./gmedia ps5 --source /media/PS5 --output ./ps5
./gmedia switch --source /media/Album --output ./switch
```

- `--scan` counts pending files without uploading. `--output` keeps processed copies. Add `--no-upload` to export all files without changing upload history.
- Steam uses the most recent account in `~/.local/share/Steam` on Linux or the default Windows installation. Override with `STEAM_DIR`. Game titles come from the local cache, Steam Store, then SteamDB.
- PS5 scans recursively for JPG, MP4 and WebM files with a `YYYYMMDDhhmmss` timestamp. Switch reads one folder per game and also supports JPEG and MOV. Undated Switch files use modification time. Choose an output outside the source folder.
- Set `EXIFTOOL_PATH` to an executable or directory if needed. If metadata fails, Steam and Switch keep a copy without the new tags. PS5 reports a failure.

## Upgrading from Python

The CLI is now a standalone Go executable. Replace `uv run gmedia` with `./gmedia` after building it. Keep your existing `.env` and run the binary from the same directory as your `*_tracker.json` files. Decky reuses its settings and runtime directories and ignores `.env`. The CLI and plugin keep separate histories.

Confirmed uploads and duplicates are tracked by name and capture time. Rerun the same command to retry failures. Older files missing from the history can now be picked up. A tracker with only a timestamp retains its cutoff. Previous export-only entries are indistinguishable from uploads, so review your history if you used `--no-upload` with the Python version.

## Development

`nix develop` provides the tools. Building the frontend uses Node 22 and pnpm 11.

- `make test` runs the Go and Decky bridge tests.
- `make lint` checks Go formatting and runs vet and Staticcheck. The pinned Staticcheck version may download a newer Go toolchain.
- `make decky-package` builds and verifies `build/decky/game-media-sync-decky.zip`.
- `make ci` runs all checks and builds the plugin.

The CLI is one Go package. `discover.go` finds captures, `media.go` prepares copies, `immich.go` streams uploads, and `sync.go` manages progress and tracking. Decky's Python bridge runs the same CLI and reads JSON lines.
