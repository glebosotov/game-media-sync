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
	"strings"
	"time"
)

// The existing source filenames and JSON schema are independent of destination.
func historyPath(kind string) string {
	if kind == "screenshots" {
		return "upload_tracker.json"
	}
	return kind + "_tracker.json"
}

type historyKey struct {
	name  string
	stamp int64
}

func (r record) identity() historyKey {
	return historyKey{cmp.Or(r.Path, r.Clip, filepath.Join(r.Game, r.Filename)), r.Created}
}

func loadHistory(path string) (tracker, bool, error) {
	var t tracker
	data, err := os.ReadFile(path)
	exists := err == nil
	if exists {
		err = json.Unmarshal(data, &t)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return t, false, fmt.Errorf("%s: %w", path, err)
	}
	if len(t.Items) == 0 {
		t.Legacy = max(t.Legacy, t.Last)
	}

	// Early Collect builds used an album fingerprint. Read those files without
	// changing them. The next successful sync writes the union to the shared file.
	old, err := filepath.Glob("ente_" + strings.Repeat("[0-9a-f]", 32) + "_" + path)
	if err != nil {
		return t, false, err
	}
	if len(old) == 0 {
		return t, exists, nil
	}
	seen := make(map[historyKey]bool, len(t.Items))
	for _, r := range t.Items {
		seen[r.identity()] = true
	}
	for _, name := range old {
		data, err := os.ReadFile(name)
		if err != nil {
			return t, false, err
		}
		var previous tracker
		if err = json.Unmarshal(data, &previous); err != nil {
			return t, false, fmt.Errorf("%s: %w", name, err)
		}
		for _, r := range previous.Items {
			if !seen[r.identity()] {
				t.Items = append(t.Items, r)
				seen[r.identity()] = true
			}
		}
		t.Last = max(t.Last, previous.Last)
	}
	return t, true, nil
}

func (t *tracker) initialize(kind, policy string, items []media) error {
	switch policy {
	case "all":
	case "new":
		for _, m := range items {
			t.Items = append(t.Items, m.record(kind))
		}
	default:
		return errors.New("choose --initial-sync all or new")
	}
	return nil
}

func (t *tracker) remember(r record, recheck bool) {
	if recheck {
		t.Items = slices.DeleteFunc(t.Items, func(old record) bool { return old.identity() == r.identity() })
	}
	t.Items = append(t.Items, r)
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
	if len(t.Items) == 0 && t.Legacy == 0 {
		t.Legacy = t.Last
	}
	done := map[historyKey]bool{}
	legacyPS5 := map[historyKey]bool{}
	for _, r := range t.Items {
		id := r.identity()
		if r.Path == "" && r.Game == "" && r.Clip == "" {
			legacyPS5[historyKey{r.Filename, r.Created}] = true
		}
		done[id] = true
	}
	pending := slices.DeleteFunc(items, func(m media) bool {
		stamp := m.created.Unix()
		if stamp <= t.Legacy || done[historyKey{m.name, stamp}] {
			return true
		}
		// Older PS5 trackers stored the basename without the source folder.
		return m.app == "" && m.game == "" && legacyPS5[historyKey{filepath.Base(m.name), stamp}]
	})
	slices.SortFunc(pending, func(a, b media) int {
		return cmp.Or(a.created.Compare(b.created), cmp.Compare(a.name, b.name))
	})
	return pending
}
