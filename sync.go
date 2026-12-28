package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

type options struct {
	kind, source, output string
	export, scan, json   bool
	server               immich
	games                gameNames
}

type record struct {
	Filename string `json:"filename,omitempty"`
	Clip     string `json:"clip_name,omitempty"`
	Game     string `json:"game,omitempty"`
	App      uint64 `json:"game_id,omitempty"`
	Path     string `json:"path,omitempty"`
	Created  int64  `json:"creation_time"`
	Uploaded string `json:"upload_time"`
}

type tracker struct {
	Last   int64    `json:"last_upload_time"`
	Items  []record `json:"uploaded_items"`
	Legacy int64    `json:"legacy_cutoff,omitempty"`
}

func saveJSON(path string, data any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".gmedia-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := errors.Join(json.NewEncoder(f).Encode(data), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (m media) record(kind string) record {
	r := record{Filename: m.name, Created: m.created.Unix(), Uploaded: time.Now().Format(time.RFC3339)}
	switch kind {
	case "clips":
		r.Clip, r.Filename = m.name, ""
		r.App, _ = strconv.ParseUint(m.app, 10, 64)
	case "switch", "ps5":
		r.Game = m.game
		r.Path = m.name
		r.Filename = filepath.Base(m.name)
	}
	return r
}

func (t *tracker) pending(items []media) []media {
	// Old trackers sometimes contain only a timestamp. Otherwise use exact
	// identities so backfilled files and failed siblings remain eligible.
	if len(t.Items) == 0 {
		t.Legacy = t.Last
	}
	type key struct {
		name  string
		stamp int64
	}
	done := map[key]bool{}
	legacyPS5 := map[key]bool{}
	for _, r := range t.Items {
		name := cmp.Or(r.Path, r.Clip, filepath.Join(r.Game, r.Filename))
		if r.Path == "" && r.Game == "" && r.Clip == "" {
			legacyPS5[key{r.Filename, r.Created}] = true
		}
		done[key{name, r.Created}] = true
	}
	pending := slices.DeleteFunc(items, func(m media) bool {
		stamp := m.created.Unix()
		if stamp <= t.Legacy || done[key{m.name, stamp}] {
			return true
		}
		// Older PS5 trackers stored the basename without the source folder.
		return m.app == "" && m.game == "" && legacyPS5[key{filepath.Base(m.name), stamp}]
	})
	slices.SortFunc(pending, func(a, b media) int {
		return cmp.Or(a.created.Compare(b.created), cmp.Compare(a.name, b.name))
	})
	return pending
}

type summary struct {
	Kind       string `json:"kind"`
	Total      int    `json:"total"`
	New        int    `json:"new"`
	Last       int64  `json:"lastUploadTime"`
	OK         int    `json:"ok"`
	Failed     int    `json:"failed"`
	Duplicates int    `json:"duplicates"`
	Status     string `json:"status"`
	Message    string `json:"message"`
}

func (o options) sync() (summary, error) {
	s := summary{Kind: o.kind}
	var items []media
	var err error
	steam := o.kind == "clips" || o.kind == "screenshots"
	if steam {
		items, err = steamMedia(o.kind)
	} else {
		items, err = consoleMedia(o.kind, o.source)
	}
	if err != nil {
		return s, err
	}
	path := o.kind + "_tracker.json"
	if o.kind == "screenshots" {
		path = "upload_tracker.json"
	}
	var t tracker
	if !o.export {
		data, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(data, &t)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return s, fmt.Errorf("%s: %w", path, err)
		}
	}
	pending := t.pending(items)
	s.Total, s.New, s.Last = len(items), len(pending), t.Last
	if o.scan {
		return s, nil
	}
	if s.New == 0 {
		s.Status = "up_to_date"
		if s.Total == 0 {
			s.Status = "empty"
		}
		s.Message = o.kind + ": nothing new"
		return s, nil
	}
	if o.kind == "clips" && !available("ffmpeg") {
		s.Status, s.Message, s.Failed = "dependency_error", "Clips: missing ffmpeg", s.New
		return s, nil
	}
	if steam {
		o.games = loadNames()
	}
	for i, m := range pending {
		if o.json {
			json.NewEncoder(os.Stdout).Encode(map[string]any{
				"phase": o.kind, "current": i + 1, "total": s.New,
				"filename": m.name, "progress": float64(i) / float64(s.New),
			})
		} else {
			fmt.Printf("[%d/%d] %s ", i+1, s.New, m.name)
		}
		status, err := m.process(o)
		if err != nil {
			s.Failed++
			fmt.Fprintln(os.Stderr, m.name, err)
			continue
		}
		if !o.json {
			fmt.Println(status)
		}
		if status == "duplicate" {
			s.Duplicates++
		} else {
			s.OK++
		}
		if !o.export {
			t.Items = append(t.Items, m.record(o.kind))
			t.Last = max(t.Last, m.created.Unix())
		}
	}
	switch s.Failed {
	case 0:
		s.Status = "processed"
	case s.New:
		s.Status = "failed"
	default:
		s.Status = "partial"
	}
	if !o.export && s.Failed < s.New {
		s.Last = t.Last
		err = saveJSON(path, t)
	}
	s.Message = fmt.Sprintf("%s: %d ok, %d duplicates, %d failed", o.kind, s.OK, s.Duplicates, s.Failed)
	return s, err
}
