package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

func exiftool() string {
	if path := os.Getenv("EXIFTOOL_PATH"); path != "" {
		for _, candidate := range []string{path, filepath.Join(path, "exiftool")} {
			if available(candidate) {
				return candidate
			}
		}
	}
	return "exiftool"
}

func mediaCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, "IMMICH_API_KEY=") || strings.HasPrefix(entry, "ENTE_")
	})
	return cmd
}

func runTool(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := mediaCommand(ctx, name, args...)
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func concatenate(dest, dir string, files ...string) error {
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	for _, path := range files {
		f, err := os.Open(filepath.Join(dir, path))
		if err == nil {
			_, err = io.Copy(out, f)
			f.Close()
		}
		if err != nil {
			out.Close()
			return err
		}
	}
	return out.Close()
}

func convertClip(dir, dest string) error {
	sessions, _ := fs.Glob(os.DirFS(dir), "video/*/session.mpd")
	if len(sessions) == 0 {
		return errors.New("no session.mpd")
	}
	dir = filepath.Join(dir, filepath.Dir(sessions[0]))
	segments := os.DirFS(dir)
	args := []string{"-v", "error", "-nostdin", "-y"}
	for _, stream := range []string{"stream0", "stream1"} {
		chunks, _ := fs.Glob(segments, "chunk-"+stream+"-*.m4s")
		if len(chunks) == 0 {
			if stream == "stream0" {
				return errors.New("no video segments")
			}
			break
		}
		init, _ := fs.Glob(segments, "init-"+stream+".m4s")
		track := filepath.Join(filepath.Dir(dest), stream+".mp4")
		files := append(init, chunks...)
		if err := concatenate(track, dir, files...); err != nil {
			return err
		}
		args = append(args, "-i", track)
	}
	return runTool("ffmpeg", append(args, "-c", "copy", dest)...)
}

var platforms = map[string]struct{ maker, model string }{
	"SteamDeck": {"Valve", "Steam Deck"}, "PC": {"", "PC"},
	"PS4": {"Sony Interactive Entertainment", "PlayStation 4"}, "PS5": {"Sony Interactive Entertainment", "PlayStation 5"},
	"SwitchLite": {"Nintendo", "Nintendo Switch Lite"}, "Switch2": {"Nintendo", "Nintendo Switch 2"},
}

func platformFor(kind, selected string) (string, error) {
	choices := []string{"SteamDeck", "PC"}
	switch kind {
	case "switch":
		choices = []string{"Switch2", "SwitchLite"}
	case "ps5":
		choices = []string{"PS5", "PS4"}
	}
	if selected == "" {
		return choices[0], nil
	}
	if !slices.Contains(choices, selected) {
		return "", fmt.Errorf("choose --platform %s for this source", strings.Join(choices, " or "))
	}
	return selected, nil
}

func (m media) metadata(kind, dest string) error {
	camera := platforms[m.platform]
	make, model := camera.maker, camera.model
	args := []string{"-api", "LargeFileSupport=1", "-Make=" + make, "-Model=" + model}
	switch strings.ToLower(filepath.Ext(dest)) {
	case ".webm", ".mov":
		stamp := m.created.Format(time.RFC3339)
		args = []string{"-v", "error", "-nostdin", "-y", "-i", m.path, "-c", "copy"}
		for _, value := range []string{"creation_time=" + stamp, "date=" + stamp, "make=" + make, "manufacturer=" + make, "model=" + model, "title=" + m.game, "comment=" + m.game, "description=" + m.game} {
			args = append(args, "-metadata", value)
		}
		if strings.EqualFold(filepath.Ext(dest), ".mov") {
			args = append(args, "-movflags", "use_metadata_tags")
		}
		return runTool("ffmpeg", append(args, dest)...)
	case ".mp4":
		stamp := m.created.UTC().Format("2006:01:02 15:04:05")
		args = append(args, "-Keys:Make="+make, "-Keys:Model="+model, "-CreateDate="+stamp, "-ModifyDate="+stamp, "-MediaCreateDate="+stamp, "-MediaModifyDate="+stamp)
		if m.game != "" {
			args = append(args, "-Title="+m.game, "-Comment="+m.game, "-Description="+m.game)
		}
	default:
		stamp := m.created.Format("2006:01:02 15:04:05")
		args = append(args, "-ModifyDate="+stamp, "-DateTimeOriginal="+stamp, "-CreateDate="+stamp)
		if m.game != "" {
			args = append(args, "-ImageDescription="+m.game)
		}
	}
	if kind == "clips" {
		return runTool(exiftool(), append(args, "-overwrite_original", dest)...)
	}
	return runTool(exiftool(), append(args, "-o", dest, m.path)...)
}

func (m media) process(o options) (string, error) {
	platform, err := platformFor(o.kind, o.platform)
	if err != nil {
		return "", err
	}
	m.platform = platform
	info, err := os.Stat(m.path)
	if err != nil {
		return "", err
	}
	rel := m.name
	if m.app != "" {
		m.game = o.games.resolve(m.app)
		folder := strings.NewReplacer("/", "_", "\\", "_").Replace(m.game)
		if !filepath.IsLocal(folder) || folder == "." {
			folder = "Unknown"
		}
		rel = filepath.Join(folder, filepath.Base(m.name))
		if o.kind == "clips" {
			rel += ".mp4"
		} else {
			// Track the VDF time, but embed the original screenshot mtime.
			m.created = info.ModTime()
		}
	}
	if o.kind == "ps5" {
		base := filepath.Base(m.name)
		if at := dateDigits.FindStringIndex(base); at != nil {
			m.game = strings.TrimRight(base[:at[0]], " _-")
		}
	}
	if o.title != "" {
		m.game = o.title
	}
	// Stage beside the output so failed conversions never replace a good file.
	final := filepath.Join(o.output, rel)
	parent := ""
	if o.output != "" {
		parent = filepath.Dir(final)
		if err = os.MkdirAll(parent, 0755); err != nil {
			return "", err
		}
		if prev, err := os.Stat(final); err == nil && os.SameFile(info, prev) {
			return "", errors.New("output would replace input")
		}
	}
	temp, err := os.MkdirTemp(parent, ".gmedia-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	dest := filepath.Join(temp, filepath.Base(rel))
	if o.kind == "clips" {
		if err := convertClip(m.path, dest); err != nil {
			return "", err
		}
	}
	if err = m.metadata(o.kind, dest); err != nil {
		if o.kind == "ps5" {
			return "", fmt.Errorf("metadata: %w", err)
		}
		fmt.Fprintln(os.Stderr, "metadata unavailable:", err)
		if o.kind != "clips" {
			if err = concatenate(dest, "", m.path); err != nil {
				return "", err
			}
		}
	}
	if err = os.Chtimes(dest, m.created, m.created); err != nil {
		return "", err
	}
	if o.output != "" {
		if err = os.Rename(dest, final); err != nil {
			return "", err
		}
		dest = final
	}
	if o.export {
		return "exported", nil
	}
	return o.server.upload(dest, m)
}

func preview(path string) ([]byte, int, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	video, duration := 0, 0
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".webm", ".mov":
		video = 1
		data, err := mediaCommand(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file,pipe", "-show_entries", "format=duration", "-of", "csv=p=0", path).Output()
		if err != nil {
			return nil, 0, 0, errors.New("ffprobe could not inspect video")
		}
		seconds, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
		if err != nil || seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
			return nil, 0, 0, errors.New("invalid video duration")
		}
		duration = int(math.Ceil(seconds))
	}
	data, err := mediaCommand(ctx, "ffmpeg", "-v", "error", "-nostdin", "-protocol_whitelist", "file,pipe", "-i", path, "-frames:v", "1", "-vf", "scale=640:640:force_original_aspect_ratio=decrease", "-f", "image2pipe", "-c:v", "mjpeg", "pipe:1").Output()
	if err != nil || len(data) == 0 || len(data) > 1<<20 {
		return nil, 0, 0, errors.New("ffmpeg could not create Ente thumbnail")
	}
	return data, video, duration, nil
}
