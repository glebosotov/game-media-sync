import {
  ButtonItem, PanelSection, PanelSectionRow, ProgressBarWithInfo, TextField, staticClasses,
} from "@decky/ui";
import { callable, definePlugin, toaster } from "@decky/api";
import { useEffect, useState } from "react";
import { FaPhotoVideo } from "react-icons/fa";

type Provider = "immich" | "ente";
type Fields = { provider: Provider; serverUrl: string; exiftoolPath: string; enteApi: string; enteStorage: string; enteTags: string };
type Settings = Fields & { hasApiKey: boolean; hasEnteLink: boolean };
type Bucket = { total: number; new: number; initialized: boolean };
type Scan = {
  screenshots: Bucket;
  clips: Bucket;
  dependencies: { ffmpeg: boolean; ffprobe: boolean; exiftool: boolean };
};
type Run = {
  running: boolean;
  phase: string;
  progress: number;
  current: number;
  total: number;
  filename: string;
  lastResult: { summaries: { message: string }[]; scan: Scan } | null;
  lastError: string;
};

const modes = { screenshots: "Sync Screenshots", clips: "Sync Clips", all: "Sync All" };
type Mode = keyof typeof modes;
const getSettings = callable<[], Settings>("get_settings");
const saveSettings = callable<[Fields & { apiKey?: string; enteLink?: string; clearEnteLink?: boolean }], Settings>("save_settings");
const scanMedia = callable<[], Scan>("scan");
const initialize = callable<["all" | "new"], Scan>("initialize_history");
const startSync = callable<[Mode, boolean], Run>("start_sync");
const getRunState = callable<[], Run>("get_run_state");

function Content() {
  const [settings, setSettings] = useState<Settings>();
  const [provider, setProvider] = useState<Provider>("immich");
  const [enteApi, setEnteApi] = useState("");
  const [enteStorage, setEnteStorage] = useState("");
  const [enteTags, setEnteTags] = useState("");
  const [enteLink, setEnteLink] = useState("");
  const [serverUrl, setServerUrl] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [exiftoolPath, setExiftoolPath] = useState("");
  const [scan, setScan] = useState<Scan>();
  const [run, setRun] = useState<Run>();
  const [connection, setConnection] = useState(false);
  const [options, setOptions] = useState(false);
  const [advanced, setAdvanced] = useState(false);
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState("");

  const locked = busy || !!run?.running;
  const ente = provider === "ente";
  const canSync = settings?.provider === provider && (ente
    ? settings.hasEnteLink && enteApi === settings.enteApi && enteStorage === settings.enteStorage && enteTags === settings.enteTags && !enteLink
    : settings.serverUrl && settings.hasApiKey && settings.serverUrl === serverUrl && !apiKey);
  const tools = scan?.dependencies;
  const summary = run?.lastResult?.summaries.map(s => s.message).join(" | ");

  function showSettings(saved: Settings) {
    setSettings(saved);
    setConnection(saved.provider === "ente" ? !saved.hasEnteLink : !saved.hasApiKey);
    setProvider(saved.provider);
    setEnteApi(saved.enteApi);
    setEnteStorage(saved.enteStorage);
    setEnteTags(saved.enteTags);
    setEnteLink("");
    setServerUrl(saved.serverUrl);
    setExiftoolPath(saved.exiftoolPath);
    setApiKey("");
  }

  useEffect(() => {
    const report = (error: unknown) => setStatus(String(error));
    getSettings().then(showSettings).catch(report);
    scanMedia().then(setScan).catch(report);
    getRunState().then(setRun).catch(report);
  }, []);

  useEffect(() => {
    if (!run?.running) return;
    const id = window.setInterval(async () => {
      try {
        const next = await getRunState();
        setRun(next);
        if (next.lastResult) setScan(next.lastResult.scan);
      } catch (error) {
        setStatus(String(error));
      }
    }, 1000);
    return () => window.clearInterval(id);
  }, [run?.running]);

  async function save(clearEnteLink = false) {
    const saved = await saveSettings({
      provider, serverUrl: ente ? settings?.serverUrl ?? "" : serverUrl, exiftoolPath, enteApi, enteStorage, enteTags,
      apiKey: ente ? undefined : apiKey.trim() || undefined,
      enteLink: ente && !clearEnteLink ? enteLink.trim() || undefined : undefined, clearEnteLink,
    });
    showSettings(saved);
    setRun(undefined);
    setScan(undefined);
    setScan(await scanMedia());
    setAdvanced(false);
    setStatus("Settings saved");
    toaster.toast({ title: "Game Media Sync", body: "Settings saved" });
  }

  function button(label: string, action: () => Promise<void>, disabled = false) {
    async function click() {
      setBusy(true);
      setStatus("");
      try {
        await action();
      } catch (error) {
        setStatus(String(error));
      } finally {
        setBusy(false);
      }
    }

    return (
      <PanelSectionRow key={label}>
        <div style={{ width: "100%" }}>
          <ButtonItem layout="below" disabled={locked || disabled} onClick={click}>
            <span style={{ display: "block", width: "100%", minWidth: "220px", textAlign: "center" }}>
              {label}
            </span>
          </ButtonItem>
        </div>
      </PanelSectionRow>
    );
  }

  function unavailable(mode: Mode) {
    if (!canSync || !scan) return true;
    const videos = mode !== "screenshots" && (mode === "clips" || scan.clips.new > 0);
    if ((mode !== "clips" && !scan.screenshots.initialized) ||
        (mode !== "screenshots" && !scan.clips.initialized)) return true;
    return ((ente || videos) && !scan.dependencies.ffmpeg) || (ente && videos && !scan.dependencies.ffprobe);
  }

  function field(label: string, value: string, update: (value: string) => void,
                 props: { mustBeURL?: boolean; bIsPassword?: boolean } = {}) {
    return (
      <PanelSectionRow>
        <TextField {...props} label={label} value={value} disabled={locked}
          onChange={event => update(event.currentTarget.value)} />
      </PanelSectionRow>
    );
  }

  return (
    <>
      <PanelSection title={ente ? "Ente Collect" : "Immich"}>
        <PanelSectionRow>
          <div style={{ display: "grid", gap: "6px", fontSize: "13px" }}>
            <div>Screenshots · {counts(scan?.screenshots)}</div>
            <div>Clips · {counts(scan?.clips)}</div>
            {tools && !tools.ffmpeg && <div>FFmpeg missing</div>}
            {tools && ente && !tools.ffprobe && <div>Videos require ffprobe</div>}
            {!canSync && <div>Save connection settings to sync.</div>}
          </div>
        </PanelSectionRow>
        {scan && (!scan.screenshots.initialized || !scan.clips.initialized) ? <>
          <PanelSectionRow>
            <div style={{ fontSize: "12px" }}>First sync · Choose once for screenshots and clips. Existing history is kept. Nothing uploads yet.</div>
          </PanelSectionRow>
          {button("Include existing media", async () => setScan(await initialize("all")))}
          {button("Only new media", async () => setScan(await initialize("new")))}
        </> : button("Sync All", async () => setRun(await startSync("all", false)), unavailable("all"))}
        {button("Refresh Scan", async () => setScan(await scanMedia()))}
      </PanelSection>

      <PanelSection title="Status">
        {run?.running && (
          <PanelSectionRow>
            <ProgressBarWithInfo nProgress={run.progress} sOperationText={progressText(run)} />
          </PanelSectionRow>
        )}
        <PanelSectionRow>
          <div style={{ fontSize: "13px", lineHeight: 1.35, overflowWrap: "anywhere" }}>
            {run?.lastError || status || summary || "Idle"}
          </div>
        </PanelSectionRow>
      </PanelSection>
      <PanelSection>
        {button(options ? "▾ Sync options" : "▸ Sync options", async () => setOptions(!options))}
        {options && <>
          {(["screenshots", "clips"] as const).map(mode => button(modes[mode],
            async () => setRun(await startSync(mode, false)), unavailable(mode)))}
        </>}
        {button(connection ? "▾ Connection" : "▸ Connection", async () => setConnection(!connection))}
        {connection && <>
          {button(ente ? "Switch to Immich" : "Switch to Ente", async () => {
            setProvider(ente ? "immich" : "ente");
            setEnteLink("");
            setApiKey("");
          }, !settings)}
          {ente ? <>
            {field(settings?.hasEnteLink ? "Collect link saved" : "Collect link", enteLink, setEnteLink, { bIsPassword: true })}
            {field("Self-hosted API URL (optional)", enteApi, setEnteApi, { mustBeURL: true })}
            <PanelSectionRow>
              <div style={{ fontSize: "12px" }}>The link allows reading and adding files. For self-hosting set storage origins under Advanced.</div>
            </PanelSectionRow>
            {settings?.hasEnteLink && button("Forget local link", () => save(true))}
          </> : <>
            {field("Server URL", serverUrl, setServerUrl, { mustBeURL: true })}
            {field(settings?.hasApiKey ? "API key saved" : "API key", apiKey, setApiKey, { bIsPassword: true })}
          </>}
        </>}
        {button(advanced ? "▾ Advanced" : "▸ Advanced", async () => setAdvanced(!advanced))}
        {advanced && <>
          {ente && field("Storage origins (comma-separated)", enteStorage, setEnteStorage)}
          {ente && field("Caption tags · #{platform}", enteTags, setEnteTags)}
          {field("ExifTool path", exiftoolPath, setExiftoolPath)}
          <PanelSectionRow>
            <div style={{ fontSize: "12px" }}>{tools?.exiftool ? "ExifTool ready" : "ExifTool unavailable"} · Recheck includes previously skipped files.</div>
          </PanelSectionRow>
          {button("Recheck and upload all", async () => setRun(await startSync("all", true)),
            unavailable("all") || (!!scan?.clips.total && (!tools?.ffmpeg || (ente && !tools?.ffprobe))))}
        </>}
        {(connection || advanced) && button("Save Settings", () => save(), !settings)}
      </PanelSection>
    </>
  );
}

function counts(bucket?: Bucket) {
  return bucket ? `${bucket.new} new / ${bucket.total} total` : "scanning";
}

function progressText({ phase, total, current, filename }: Run) {
  const count = total ? ` ${current}/${total}` : "";
  return phase + count + (filename ? ` - ${filename}` : "");
}

export default definePlugin(() => ({
  name: "Game Media Sync",
  titleView: <div className={staticClasses.Title}>Game Media Sync</div>,
  content: <Content />,
  icon: <FaPhotoVideo />,
}));
