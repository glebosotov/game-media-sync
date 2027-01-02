package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/andygrunwald/vdf"
)

type media struct {
	path, name, game, app, platform string
	created                         time.Time
}

func object(v any) map[string]any { m, _ := v.(map[string]any); return m }

func readVDF(path, section string) (map[string]any, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := vdf.NewParser(f).Parse()
	for key, value := range data {
		if strings.EqualFold(key, section) {
			return object(value), err
		}
	}
	return nil, err
}

func steamUser() (string, error) {
	root := os.Getenv("STEAM_DIR")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".local/share/Steam")
		switch runtime.GOOS {
		case "darwin":
			root = filepath.Join(home, "Library/Application Support/Steam")
		case "windows":
			root = "C:/Program Files (x86)/Steam"
		}
	}
	users, err := readVDF(filepath.Join(root, "config/loginusers.vdf"), "users")
	if err != nil {
		return "", err
	}
	for id, user := range users {
		if object(user)["MostRecent"] == "1" {
			n, err := strconv.ParseUint(id, 10, 64)
			if err != nil {
				return "", err
			}
			return filepath.Join(root, "userdata", fmt.Sprint(uint32(n))), nil
		}
	}
	return "", errors.New("no recent Steam account")
}

func modified(d fs.DirEntry) (time.Time, error) {
	info, err := d.Info()
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime(), nil
}

var clipName = regexp.MustCompile(`^clip_(\d+)_(\d{8}_\d{6})$`)

func steamMedia(kind string) ([]media, error) {
	user, err := steamUser()
	if err != nil {
		return nil, err
	}
	var items []media
	if kind == "clips" {
		dir := filepath.Join(user, "gamerecordings/clips")
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, entry := range entries {
			m := clipName.FindStringSubmatch(entry.Name())
			if !entry.IsDir() || m == nil {
				continue
			}
			t, err := time.ParseInLocation("20060102_150405", m[2], time.Local)
			if err != nil {
				t, err = modified(entry)
				if err != nil {
					return nil, err
				}
			}
			items = append(items, media{path: filepath.Join(dir, m[0]), name: m[0], app: m[1], created: t})
		}
		return items, nil
	}
	dir := filepath.Join(user, "760")
	games, err := readVDF(filepath.Join(dir, "screenshots.vdf"), "screenshots")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for app, shots := range games {
		if _, err := strconv.ParseUint(app, 10, 64); err != nil {
			continue
		}
		for _, shot := range object(shots) {
			s := object(shot)
			name, _ := s["filename"].(string)
			stamp, err := strconv.ParseInt(fmt.Sprint(s["creation"]), 10, 64)
			if err != nil || !filepath.IsLocal(name) {
				continue
			}
			items = append(items, media{path: filepath.Join(dir, "remote", name), name: name, app: app, created: time.Unix(stamp, 0)})
		}
	}
	return items, nil
}

var extensions = map[string][]string{
	"ps5":    {".jpg", ".mp4", ".webm"},
	"switch": {".jpg", ".jpeg", ".mp4", ".webm", ".mov"},
}

var dateDigits = regexp.MustCompile(`\d{14}`)
var edition = regexp.MustCompile(` [–-] (Nintendo Switch 2( Edition)?|Switch 2 Edition)$`)

func consoleMedia(kind, root string) ([]media, error) {
	var items []media
	err := fs.WalkDir(os.DirFS(root), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		rel := filepath.FromSlash(name)
		game := ""
		if kind == "switch" {
			dir := filepath.Dir(rel)
			hidden := strings.HasPrefix(d.Name(), ".")
			if d.IsDir() && (dir != "." || hidden) {
				return filepath.SkipDir
			}
			if dir == "." || hidden {
				return nil
			}
			game = strings.TrimSpace(edition.ReplaceAllString(dir, ""))
			if game == "" || game == "." || game == ".." {
				game = dir
			}
			rel = filepath.Join(game, d.Name())
		}
		if !d.Type().IsRegular() || !slices.Contains(extensions[kind], strings.ToLower(filepath.Ext(name))) {
			return nil
		}
		date := dateDigits.FindString(d.Name())
		t, err := time.ParseInLocation("20060102150405", date, time.Local)
		if date == "" && kind == "switch" {
			t, err = modified(d)
			if err != nil {
				return err
			}
		} else if err != nil {
			return nil
		}
		items = append(items, media{path: filepath.Join(root, name), name: rel, game: game, created: t})
		return nil
	})
	return items, err
}
