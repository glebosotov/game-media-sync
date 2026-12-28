import {
  ButtonItem, PanelSection, PanelSectionRow, ProgressBarWithInfo, TextField, staticClasses,
} from "@decky/ui";
import { callable, definePlugin, toaster } from "@decky/api";
import { useEffect, useState } from "react";
import { FaPhotoVideo } from "react-icons/fa";

type Fields = { serverUrl: string; exiftoolPath: string };
type Settings = Fields & { hasApiKey: boolean };
type Bucket = { total: number; new: number };
type Scan = {
  screenshots: Bucket;
  clips: Bucket;
  dependencies: { ffmpeg: boolean; exiftool: boolean };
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
const saveSettings = callable<[Fields & { apiKey?: string }], Settings>("save_settings");
const scanMedia = callable<[], Scan>("scan");
const startSync = callable<[Mode], Run>("start_sync");
const getRunState = callable<[], Run>("get_run_state");

function Content() {
  const [settings, setSettings] = useState<Settings>();
  const [serverUrl, setServerUrl] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [exiftoolPath, setExiftoolPath] = useState("");
  const [scan, setScan] = useState<Scan>();
  const [run, setRun] = useState<Run>();
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState("");

  const locked = busy || !!run?.running;
  const canSync = settings?.serverUrl && settings.hasApiKey;
  const tools = scan?.dependencies;
  const summary = run?.lastResult?.summaries.map(s => s.message).join(" | ");

  function showSettings(saved: Settings) {
    setSettings(saved);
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

  async function save() {
    showSettings(await saveSettings({ serverUrl, exiftoolPath, apiKey: apiKey.trim() || undefined }));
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
      <PanelSection title="Immich">
        {field("Server URL", serverUrl, setServerUrl, { mustBeURL: true })}
        {field(settings?.hasApiKey ? "API key saved" : "API key", apiKey, setApiKey, { bIsPassword: true })}
        {button("Save Settings", save)}
      </PanelSection>

      <PanelSection title="Tools">
        {field("ExifTool path", exiftoolPath, setExiftoolPath)}
        <PanelSectionRow>
          <div style={{ fontSize: "12px", lineHeight: 1.35, opacity: 0.75 }}>
            {exiftoolPath ? "Using custom ExifTool location" : "Blank uses exiftool from PATH"}
          </div>
        </PanelSectionRow>
      </PanelSection>

      <PanelSection title="Steam Media">
        <PanelSectionRow>
          <div style={{ display: "grid", gap: "6px", fontSize: "13px" }}>
            <div>Screenshots: {counts(scan?.screenshots)}</div>
            <div>Clips: {counts(scan?.clips)}</div>
            <div>Tools: {tools ? [
              tools.ffmpeg ? "clips ready" : "ffmpeg missing",
              tools.exiftool ? "metadata ready" : "exiftool missing",
            ].join(", ") : "checking"}</div>
          </div>
        </PanelSectionRow>
        {button("Refresh Scan", async () => setScan(await scanMedia()))}
        {(Object.keys(modes) as Mode[]).map(mode => button(
          modes[mode],
          async () => setRun(await startSync(mode)),
          !canSync || (mode === "clips" && tools?.ffmpeg === false),
        ))}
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
