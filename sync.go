package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type uploader interface {
	upload(string, media) (string, error)
}

type options struct {
	kind, source, output string
	export, scan, json   bool
	server               uploader
	progress             func(int, int)
	onError              func(error)
	initial              string
	recheck              bool
	platform, title      string
	games                gameNames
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

type summary struct {
	Initialized bool `json:"initialized"`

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
	path := historyPath(o.kind)
	var t tracker
	if !o.export {
		t, s.Initialized, err = loadHistory(path)
		if err != nil {
			return s, err
		}
	}
	if o.initial != "" {
		if s.Initialized {
			return s, errors.New("this source already has a sync history")
		}
		if err = t.initialize(o.kind, o.initial, items); err != nil {
			return s, err
		}
		s.Total = len(items)
		s.Initialized = true
		s.Message = fmt.Sprintf("%s: initialized with %d records, nothing uploaded", o.kind, len(t.Items))
		s.Status = "initialized"
		return s, saveJSON(path, t)
	}
	pending := items
	if !o.recheck {
		pending = t.pending(items)
	}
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
		if o.progress != nil {
			o.progress(i+1, s.New)
		} else if o.json {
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
			if o.onError != nil {
				o.onError(err)
			} else {
				fmt.Fprintln(os.Stderr, m.name, err)
			}
			continue
		}
		if !o.json && o.progress == nil {
			fmt.Println(status)
		}
		if status == "duplicate" {
			s.Duplicates++
		} else {
			s.OK++
		}
		if !o.export {
			t.remember(m.record(o.kind), o.recheck)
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
