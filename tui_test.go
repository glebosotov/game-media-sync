//go:build !decky

package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestDashboard(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("STEAM_DIR", "Steam")
	t.Setenv("GMEDIA_PROVIDER", "ente")
	t.Setenv("ENTE_LINK_FILE", "")
	write(t, "Steam/config/loginusers.vdf", `"users" { "76561197960265729" { "MostRecent" "1" } }`)
	write(t, "Steam/userdata/1/760/screenshots.vdf", `"Screenshots" { "123" { "0" { "filename" "123/one.jpg" "creation" "100" } } }`)
	write(t, "Steam/userdata/1/gamerecordings/clips/clip_123_20240102_030405/video/stream/session.mpd", "")
	d := newDashboard()
	d.Update(d.Init()())
	selectRow := func(label string) tea.Cmd {
		t.Helper()
		for i, row := range d.rows() {
			if row.label == label {
				d.cursor = i
				_, cmd := d.Update(tea.KeyMsg{Type: tea.KeyEnter})
				return cmd
			}
		}
		t.Fatalf("missing %s in %s", label, d.View())
		return nil
	}
	if !d.first() || len(d.counts) != 2 {
		t.Fatal(d.View())
	}
	if selectRow("Only new media") != nil || d.confirm != "new" {
		t.Fatal(d.View())
	}
	_, cmd := d.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	d.Update(cmd())
	if d.first() || len(d.counts) != 2 {
		t.Fatal(d.View())
	}
	for _, s := range d.counts {
		if s.New != 0 || s.Total != 1 {
			t.Fatal(s)
		}
	}
	selectRow("Collect link")
	const secret = "https://albums.ente.com/?t=private#hidden"
	d.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(secret), Paste: true})
	if strings.Contains(d.View(), "private") || strings.Contains(d.View(), "hidden") {
		t.Fatal("exposed secret during edit")
	}
	d.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if d.values["Collect link"] != secret || strings.Contains(d.View(), "hidden") {
		t.Fatal("masked field failed")
	}
	selectRow("Self-hosted API")
	d.input.SetValue("https://museum.example.org")
	d.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if d.values["Collect link"] != "" {
		t.Fatal("retained secret across servers")
	}
	selectRow("Destination")
	if selectRow("Sync all") != nil || d.confirm != "sync" {
		t.Fatal(d.View())
	}
}

func TestPlayStationAlias(t *testing.T) {
	t.Chdir(t.TempDir())
	write(t, "in/Game_20260101010101.jpg", "photo")
	if err := run([]string{"playstation", "--platform", "PS4", "--source", "in", "--output", "out", "--initial-sync", "new"}); err != nil {
		t.Fatal(err)
	}
	h, found, err := loadHistory("ps5_tracker.json")
	if err != nil || !found || len(h.Items) != 1 {
		t.Fatal(h, err)
	}
}
