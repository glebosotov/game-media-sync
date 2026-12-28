package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

func runTool(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stderr = os.Stderr
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, "IMMICH_API_KEY=")
	})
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

func (m media) metadata(kind, dest string) error {
	make, model := "Valve", "Steam Deck"
	switch kind {
	case "ps5":
		make, model = "Sony Interactive Entertainment", "PlayStation 5"
	case "switch":
		make, model = "Nintendo", "Nintendo Switch 2"
	}
	args := []string{"-Make=" + make, "-Model=" + model}
	switch strings.ToLower(filepath.Ext(dest)) {
	case ".webm", ".mov":
		stamp := m.created.Format(time.RFC3339)
		args = []string{"-v", "error", "-nostdin", "-y", "-i", m.path, "-c", "copy"}
		for _, value := range []string{"creation_time=" + stamp, "date=" + stamp, "make=" + make, "manufacturer=" + make, "model=" + model, "title=" + m.game, "comment=" + m.game, "description=" + m.game} {
			args = append(args, "-metadata", value)
		}
		return runTool("ffmpeg", append(args, dest)...)
	case ".mp4":
		stamp := m.created.UTC().Format("2006:01:02 15:04:05")
		args = append(args, "-CreateDate="+stamp, "-ModifyDate="+stamp, "-MediaCreateDate="+stamp, "-MediaModifyDate="+stamp)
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
	return o.server.upload(dest, m.created)
}
