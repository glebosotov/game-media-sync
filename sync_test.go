package main

import (
	"crypto/sha1"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSteam(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("STEAM_DIR", "Steam")
	write(t, "Steam/config/loginusers.vdf", `"users" { "76561197960265729" { "MostRecent" "1" } }`)
	write(t, "Steam/userdata/1/760/screenshots.vdf", `"Screenshots" {
 "123" {
 "0" { "filename" "123/one.jpg" "creation" "100" }
 "1" { "filename" "123/two.jpg" "creation" "200" }
 }
 }`)
	write(t, "upload_tracker.json", `{"last_upload_time":150,"uploaded_items":[]}`)
	write(t, "Steam/userdata/1/gamerecordings/clips/clip_123_20240102_030405/video/stream/session.mpd", "")
	s, err := (options{kind: "screenshots", scan: true}).sync()
	if err != nil || s.Total != 2 || s.New != 1 {
		t.Fatal(s, err)
	}
	t.Setenv("PATH", "")
	s, err = (options{kind: "clips"}).sync()
	if err != nil || s.New != 1 || s.Status != "dependency_error" {
		t.Fatal(s, err)
	}
}

func TestConsoleExport(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PATH", "")
	name := "20260101010101.jpg"
	write(t, "in/Game – Nintendo Switch 2 Edition/"+name, "photo")
	write(t, "in/.hidden/"+name, "ignored")
	write(t, "in/Game/other.txt", "ignored")
	if err := run([]string{"switch", "--source", "in", "--output", "out", "--no-upload"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("out/Game/" + name)
	if err != nil || string(data) != "photo" {
		t.Fatal(string(data), err)
	}
	if _, err := os.Stat("switch_tracker.json"); !os.IsNotExist(err) {
		t.Fatal("export changed upload state")
	}
	write(t, "PS5/a/b/Game_"+name, "photo")
	files, err := consoleMedia("ps5", "PS5")
	if err != nil || len(files) != 1 || files[0].name != "a/b/Game_"+name {
		t.Fatal(files, err)
	}
}

func TestRetry(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PATH", "")
	for _, name := range []string{"a", "b", "c"} {
		write(t, "in/Game/"+name+"20260101010101.jpg", name)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/assets" || r.Header.Get("x-api-key") != "key" || r.ContentLength <= 0 {
			t.Error("wrong request")
		}
		f, h, err := r.FormFile("assetData")
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		defer f.Close()
		data, _ := io.ReadAll(f)
		if h.Filename != string(data)+"20260101010101.jpg" || r.Header.Get("x-immich-checksum") != fmt.Sprintf("%x", sha1.Sum(data)) {
			t.Error("incorrect file or checksum")
		}
		for _, field := range []string{"fileCreatedAt", "fileModifiedAt"} {
			if _, err := time.Parse(time.RFC3339, r.FormValue(field)); err != nil {
				t.Error(err)
			}
		}
		switch string(data) {
		case "a":
			w.WriteHeader(201)
			fmt.Fprint(w, `{"id":"a","status":"created"}`)
		case "b":
			fmt.Fprint(w, `{"status":"created"}`)
		case "c":
			fmt.Fprint(w, `{"id":"c","status":"duplicate"}`)
		}
	}))
	defer server.Close()
	o := options{kind: "switch", source: "in", output: "out", server: immich{server.URL + "/api/", "key"}}
	s, err := o.sync()
	if err != nil || s.OK != 1 || s.Failed != 1 || s.Duplicates != 1 {
		t.Fatal(s, err)
	}
	write(t, "in/Game/old20250101010101.jpg", "old")
	o.scan = true
	s, err = o.sync()
	if err != nil || s.New != 2 {
		t.Fatal(s, err)
	}
}

func TestLegacyRecords(t *testing.T) {
	for _, r := range []record{{Filename: "123/a.jpg"}, {Clip: "clip_1"}, {Filename: "a.jpg", Game: "Game"}, {Filename: "b.jpg"}} {
		r.Created = 5
		tr := tracker{Items: []record{r}, Last: 5}
		items := []media{{name: "123/a.jpg", app: "123", created: time.Unix(5, 0)}, {name: "clip_1", app: "1", created: time.Unix(5, 0)}, {name: "Game/a.jpg", game: "Game", created: time.Unix(5, 0)}, {name: "dir/b.jpg", created: time.Unix(5, 0)}}
		if p := tr.pending(items); len(p) != 3 {
			t.Fatal(r, p)
		}
	}
}

func TestPS5Folders(t *testing.T) {
	first := media{name: "a.jpg", created: time.Unix(10, 0)}
	second := media{name: "nested/a.jpg", created: time.Unix(10, 0)}
	tr := tracker{Items: []record{first.record("ps5")}}
	if p := tr.pending([]media{first, second}); len(p) != 1 || p[0].name != second.name {
		t.Fatal(p)
	}
}

func TestFirstSync(t *testing.T) {
	for policy, want := range map[string]int{"all": 2, "new": 0} {
		t.Run(policy, func(t *testing.T) {
			t.Chdir(t.TempDir())
			write(t, "in/Game/a20260101010101.jpg", "first")
			write(t, "in/Game/b20260101010101.jpg", "second")
			o := options{kind: "switch", source: "in", initial: policy}
			if s, err := o.sync(); err != nil || s.OK != 0 || s.Status != "initialized" {
				t.Fatal(s, err)
			}
			if _, err := o.sync(); err == nil {
				t.Fatal("replaced existing history")
			}
			o.initial = ""
			o.scan = true
			if s, err := o.sync(); err != nil || s.New != want {
				t.Fatal(s, err)
			}
			write(t, "in/Game/c20250101010101.jpg", "backfill")
			if s, err := o.sync(); err != nil || s.New != want+1 {
				t.Fatal(s, err)
			}
			o.recheck = true
			if s, err := o.sync(); err != nil || s.New != 3 {
				t.Fatal(s, err)
			}
		})
	}
}

func TestSharedHistory(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PATH", "")
	write(t, "in/Game/a20260101010101.jpg", "first")
	c := (&albumFixture{}).client(t)
	o := options{kind: "switch", source: "in", scan: true}
	file := media{name: "Game/a20260101010101.jpg", created: time.Date(2026, 1, 1, 1, 1, 1, 0, time.Local)}
	if err := saveJSON("switch_tracker.json", tracker{Items: []record{file.record("switch")}}); err != nil {
		t.Fatal(err)
	}
	o.server = c
	if s, err := o.sync(); err != nil || s.New != 0 || !s.Initialized {
		t.Fatal(s, err)
	}
	write(t, "in/Game/b20260101010101.jpg", "second")
	file.name = "Game/b20260101010101.jpg"
	if err := saveJSON(c.prefix+"switch_tracker.json", tracker{Items: []record{file.record("switch")}}); err != nil {
		t.Fatal(err)
	}
	o.server = immich{}
	if s, err := o.sync(); err != nil || s.New != 0 || s.Total != 2 {
		t.Fatal(s, err)
	}
	write(t, "in/Game/c20250101010101.jpg", "third")
	if s, err := o.sync(); err != nil || s.New != 1 {
		t.Fatal(s, err)
	}
}
