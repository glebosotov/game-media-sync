# game-media-sync

Sync Steam screenshots and clips, PS4 and PS5 captures, and Nintendo Switch Lite and Switch 2 media to [Immich](https://immich.app/) or [Ente Photos](https://ente.io/). Use the terminal UI or CLI or install the Decky plugin on Steam Deck.

<img src="img/sync-media-to-immich.webp" alt="Sync media to Immich" width="600">

## Steam Deck

1. [Download the latest Decky ZIP](https://github.com/glebosotov/game-media-sync/releases/latest/download/game-media-sync-decky.zip) and install it through Decky Loader’s Developer settings.
2. Open **Game Media Sync → Connection**. For Immich, enter the server URL and an upload API key. For Ente, choose **Switch to Ente** and enter the [Collect settings](#ente-collect-experimental). Choose **Save Settings** to activate the destination.
3. If prompted, choose the [initial history](#first-sync-and-migration) once for screenshots and clips. Choose **Refresh Scan** to check the counts, then **Sync All**. For individual sources, expand **Sync options**.

The ZIP includes the Linux x86-64 executable. Decky supplies Python. FFmpeg must be on Decky's `PATH` to convert clips. ExifTool is optional for Steam metadata. You can set its executable or directory in the plugin.

## Desktop and CLI

Build with Go 1.24 or newer. Install FFmpeg for clip conversion and WebM/MOV metadata, and ExifTool for images and MP4 metadata.

```sh
git clone https://github.com/glebosotov/game-media-sync.git
cd game-media-sync
go build -o gmedia .
./gmedia tui
```

Running `./gmedia` in a terminal also opens the dashboard. Use ↑/↓ to move, Enter to edit or cycle a choice, Esc to cancel an edit, R to rescan and Q to quit. The desktop defaults to PC. Select the actual device before syncing. For consoles, set both folders and refresh. Choose how to handle existing captures, then confirm **Sync all** with Y. Scanning and history setup never upload files.

The dashboard reads environment variables and the local `.env`. Edits last for this session only. For self-hosted Ente, set **Self-hosted API** first, then **Advanced → Storage origins**, then the masked **Collect link**. Changing the server clears the corresponding credentials in memory.

### Command line

Run `./gmedia steam --scan` to count pending screenshots.

Scanning and first-time history setup work offline without credentials. To try a local export first, use a fresh output folder. Existing output files may be replaced.

```sh
./gmedia steam --no-upload --output ./screenshots
```

**Uploads are on by default**, even with `--output`. Immich is the default provider. Copy `.env.example` to `.env` if you don’t already have one, or set these variables in your shell.

```dotenv
IMMICH_SERVER_URL=https://photos.example.com
IMMICH_API_KEY=your-upload-key
```

Use a key with asset upload permission. Run each command from the same working directory to reuse your upload history.

```sh
./gmedia steam
./gmedia steam-clips --output ./clips
./gmedia playstation --source /media/PS5 --output ./ps5
./gmedia switch --source /media/Album --output ./switch
```

- `--scan` counts pending files without uploading. `--output` keeps processed copies. Add `--no-upload` to export all files without changing upload history.
- Steam uses the most recent account in `~/.local/share/Steam` on Linux or the default Windows installation. Override with `STEAM_DIR`. Game titles come from the local cache, Steam Store, then SteamDB.
- PS5 scans recursively for JPG, MP4 and WebM files with a `YYYYMMDDhhmmss` timestamp. Switch reads one folder per game and also supports JPEG and MOV. Undated Switch files use modification time. Choose an output outside the source folder.
- Set `EXIFTOOL_PATH` to an executable or directory if needed. If metadata fails, Steam and Switch keep a copy without the new tags. PS5 reports a failure.

## Ente Collect (experimental)

The same Go binary handles both destinations. Choose one per run with `--provider immich` or `--provider ente`. Decky runs the bundled binary. No Python packages are needed for Ente.

**A Collect link allows reading the album as well as adding files.** Use only on trusted devices. Hiding the download button does not prevent copying. Create a modern Ente album link with uploads enabled. Password-protected and guest-approval links are unsupported. Start with a synthetic capture in an empty test album. A single JPEG upload and byte-for-byte retrieval have been verified on a self-hosted server. Ente Cloud and large video uploads still need live testing.

For standard Ente Cloud links, supply only the Collect link. The client uses the Ente Cloud API and accepts only known storage hosts. For self-hosted deployments, get the HTTPS Museum API origin and the exact HTTPS upload origins from your server operator. Separate multiple storage origins with commas. The album website is never opened. The client sends the token only to Museum and encrypted objects only to configured storage hosts. It does not follow redirects. No owner login is needed on the sender.

For the CLI, store the full link in a private file outside the repository (mode 0600) or use `ENTE_LINK_FILE=-` with a secret manager piped into stdin. Keep the link out of arguments, logs, clipboard history and backups. Set these values in the environment or local `.env` file.

```dotenv
# Self-hosted only
# ENTE_API_URL=https://api.example.org
# ENTE_STORAGE_ORIGINS=https://bucket.storage.example.org
ENTE_LINK_FILE=/path/to/private/collect-link
ENTE_TAGS="#captures #{platform}"
```

```sh
./gmedia ente-probe
./gmedia steam --provider ente --scan
./gmedia steam --provider ente --platform PC
./gmedia switch --provider ente --platform SwitchLite --source ./input --output ./export
```

- Decky stores the link in its private settings file and passes it through stdin. **Forget local link** removes the saved copy. Revoke the link in Photos to end access, then run `./gmedia ente-revoked` with the old link before discarding it. Already downloaded data and previously issued storage URLs may remain usable.
- FFmpeg is required for Ente thumbnails. Videos also need ffprobe. Use ExifTool to embed camera metadata. The Steam CLI defaults to SteamDeck, playstation (also available as ps5) to PS5 and switch to Switch2. Select PC, PS4 or SwitchLite explicitly for those sources. Keep different models in separate batches. Use `--title "Game Title"` for a single-game batch. Optional caption tags go on a second line. The placeholder `{platform}` expands to the selected device.
- Scans use the same local history for all destinations. During uploads the client checks encrypted album metadata for duplicates. Independently repackaged clips and simultaneous sends can still duplicate.
- The encrypted size limit is 10 GiB. Transfers over 16 MiB use multipart uploads. Allow room for the processed copy and encrypted temporary file. Interrupted parts do not resume. If the final response is lost, the next run checks the album first. Explicit authorization and validation failures allow a retry. An unresolved `ente_*.pending` marker blocks resubmission until a matching remote file is detected or you resolve it manually. Confirm absence in Photos before clearing the corresponding marker.
- Download an original from the receiving account and run `./gmedia ente-verify --source FILE` to compare its BLAKE2b hash against the album. Check caption, date, search and playback separately. The client does not modify album visibility or delete remote files.

## First sync and migration

**History is shared across destinations.** A successful upload, a confirmed duplicate or an intentional skip counts as processed on this device. Switching providers, servers or albums keeps the same queue. This is a local record of processed captures, not a list of files present on each server. Different devices and working directories keep separate histories.

Existing source trackers are reused automatically. Records from early album-specific Collect trackers in the same directory are merged by name and capture time. The original files stay untouched. The next successful sync writes the combined history to the standard source tracker.

Decky and the terminal UI ask once for all Steam sources with missing history. Existing histories are preserved. **Include existing media** makes all existing captures eligible. **Only new media** remembers the current files, so backfilled captures with older dates remain eligible. Neither action uploads anything. The CLI includes everything by default. To skip existing Steam screenshots and clips on first use, run:

```sh
./gmedia steam --initial-sync new
./gmedia steam-clips --initial-sync new
```

Use `--initial-sync all` for an explicit empty history. Initialization refuses to overwrite an existing tracker. For consoles, pass the usual source and output arguments too.

To populate another destination or find changed files with the same name and timestamp, run `./gmedia steam --recheck --scan` to count candidates. Remove `--scan` to **process all captures, including intentional skips**. Ente checks remote hashes before uploading. Immich receives the files and handles deduplication. Decky's **Recheck and upload all** applies to both Steam sources.

## Upgrading from Python

The CLI is now a standalone Go executable. Replace `uv run gmedia` with `./gmedia` after building it. Keep your existing `.env` and run the binary from the same directory as your `*_tracker.json` files. Decky reuses its settings and runtime directories and ignores `.env`. The CLI and plugin keep separate histories.

Confirmed uploads and duplicates are tracked by name and capture time. Rerun the same command to retry failures. Older files missing from the history can now be picked up. A tracker with only a timestamp retains its cutoff. Previous export-only entries are indistinguishable from uploads, so review your history if you used `--no-upload` with the Python version.

## Development

`nix develop` provides the tools. Building the frontend uses Node 22 and pnpm 11.

- `make test` runs the Go and Decky bridge tests.
- `make lint` checks Go formatting and runs vet and Staticcheck. The pinned Staticcheck version may download a newer Go toolchain.
- `make decky-package` builds and verifies `build/decky/game-media-sync-decky.zip`.
- `make ci` runs all checks and builds the plugin.

The CLI is one Go package. `discover.go` finds captures, `media.go` prepares copies, `immich.go` and `ente.go` implement the upload providers, `sync.go` manages progress, and `history.go` tracks processed captures across destinations. Decky's Python bridge runs the same CLI and reads JSON lines.
