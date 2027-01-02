//go:build !decky

package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
)

func init() {
	desktopUI = func() error {
		if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
			return errors.New("gmedia tui requires an interactive terminal. Use gmedia --help for CLI commands")
		}
		m := newDashboard()
		program := tea.NewProgram(m, tea.WithAltScreen())
		m.send = program.Send
		_, err := program.Run()
		return err
	}
}

type dashboard struct {
	provider, device         string
	values                   map[string]string
	input                    textinput.Model
	editing, confirm, status string
	cursor, width            int
	advanced, busy           bool
	counts                   []summary
	send                     func(tea.Msg)
}

type uiResult struct {
	counts  []summary
	message string
}
type uiProgress struct {
	kind           string
	current, total int
}
type uiRow struct{ label, value string }

func newDashboard() *dashboard {
	d := &dashboard{provider: cmp.Or(os.Getenv("GMEDIA_PROVIDER"), "immich"), device: cmp.Or(os.Getenv("STEAM_PLATFORM"), "PC"),
		width: 68, values: map[string]string{
			"Server URL": os.Getenv("IMMICH_SERVER_URL"), "API key": os.Getenv("IMMICH_API_KEY"),
			"Self-hosted API": os.Getenv("ENTE_API_URL"), "Storage origins": os.Getenv("ENTE_STORAGE_ORIGINS"),
			"Caption tags": os.Getenv("ENTE_TAGS"),
		}}
	if d.provider != "ente" {
		d.provider = "immich"
	}
	if d.device != "SteamDeck" {
		d.device = "PC"
	}
	if path := os.Getenv("ENTE_LINK_FILE"); path != "" && path != "-" {
		d.values["Link file"] = path
	}
	return d
}

func (d *dashboard) Init() tea.Cmd { return d.start("scan") }
func (d *dashboard) steam() bool   { return d.device == "SteamDeck" || d.device == "PC" }
func (d *dashboard) first() bool {
	for _, s := range d.counts {
		if !s.Initialized {
			return true
		}
	}
	return false
}

func (d *dashboard) rows() []uiRow {
	rows := []uiRow{{"Destination", d.provider}, {"Device", d.device}}
	if !d.steam() {
		rows = append(rows, uiRow{"Source folder", d.values["Source folder"]}, uiRow{"Output folder", d.values["Output folder"]})
	}
	secret := "not set"
	if d.provider == "ente" {
		if d.values["Collect link"] != "" || d.values["Link file"] != "" {
			secret = "••••••••"
		}
		rows = append(rows, uiRow{"Collect link", secret}, uiRow{"Self-hosted API", cmp.Or(d.values["Self-hosted API"], "Ente Cloud")})
	} else {
		if d.values["API key"] != "" {
			secret = "••••••••"
		}
		rows = append(rows, uiRow{"Server URL", d.values["Server URL"]}, uiRow{"API key", secret})
	}
	rows = append(rows, uiRow{"Refresh scan", ""})
	if d.first() {
		rows = append(rows, uiRow{"Include existing media", ""}, uiRow{"Only new media", ""})
	} else if len(d.counts) > 0 {
		rows = append(rows, uiRow{"Sync all", ""})
	}
	rows = append(rows, uiRow{"Advanced", map[bool]string{true: "−", false: "+"}[d.advanced]})
	if d.advanced {
		if d.provider == "ente" {
			rows = append(rows, uiRow{"Storage origins", d.values["Storage origins"]}, uiRow{"Caption tags", d.values["Caption tags"]})
		}
		rows = append(rows, uiRow{"Game title", d.values["Game title"]})
		if !d.first() && len(d.counts) > 0 {
			rows = append(rows, uiRow{"Recheck and upload all", ""})
		}
	}
	return rows
}

func (d *dashboard) connection() (uploader, error) {
	v := d.values
	if d.provider == "immich" {
		if v["Server URL"] == "" || v["API key"] == "" {
			return nil, errors.New("enter an Immich server URL and API key")
		}
		return immich{v["Server URL"], v["API key"]}, nil
	}
	link := v["Collect link"]
	if link == "" && v["Link file"] != "" {
		raw, err := readLink(v["Link file"])
		if err != nil {
			return nil, err
		}
		link = raw
	}
	c, err := newEnte(v["Self-hosted API"], v["Storage origins"], link)
	if err != nil {
		return nil, err
	}
	c.tags = v["Caption tags"]
	return c, nil
}

func (d *dashboard) start(action string) tea.Cmd {
	d.busy = true
	d.confirm = ""
	d.status = "Scanning…"
	return func() tea.Msg {
		kinds := []string{"screenshots", "clips"}
		if !d.steam() {
			kinds = []string{"switch"}
			if strings.HasPrefix(d.device, "PS") {
				kinds = []string{"ps5"}
			}
		}
		var dest uploader
		var err error
		if action == "sync" || action == "recheck" {
			dest, err = d.connection()
			if err != nil {
				return uiResult{d.counts, err.Error()}
			}
		}
		var results []summary
		var notes []string
		for _, kind := range kinds {
			o := options{kind: kind, title: d.values["Game title"], platform: d.device, scan: true}
			if !d.steam() {
				o.source, o.output = d.values["Source folder"], d.values["Output folder"]
				if err := o.consolePaths(); err != nil {
					return uiResult{nil, err.Error()}
				}
			}
			s, err := o.sync()
			if err != nil {
				return uiResult{nil, err.Error()}
			}
			if action == "all" || action == "new" {
				if !s.Initialized {
					o.scan = false
					o.initial = action
				}
			} else if dest != nil {
				if !s.Initialized {
					return uiResult{nil, "History changed. Refresh the scan."}
				}
				o.scan = false
				o.server = dest
				o.recheck = action == "recheck"
				o.progress = func(i, n int) { d.send(uiProgress{kind, i, n}) }
				o.onError = func(err error) {
					if len(notes) < 3 {
						notes = append(notes, err.Error())
					}
				}
			}
			if !o.scan {
				result, err := o.sync()
				if err != nil {
					return uiResult{nil, err.Error()}
				}
				notes = append(notes, result.Message)
				o.scan = true
				o.initial = ""
				o.recheck = false
				s, err = o.sync()
				if err != nil {
					return uiResult{nil, err.Error()}
				}
			}
			results = append(results, s)
		}
		return uiResult{results, strings.Join(notes, " · ")}
	}
}

func (d *dashboard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		d.width = max(24, min(m.Width-4, 72))
	case uiResult:
		d.busy = false
		d.status = m.message
		d.counts = m.counts
		d.cursor = min(d.cursor, len(d.rows())-1)
	case uiProgress:
		d.status = fmt.Sprintf("Syncing %s · %d / %d", m.kind, m.current, m.total)
	}
	if d.busy {
		return d, nil
	}
	key, pressed := msg.(tea.KeyMsg)
	if d.editing != "" {
		if pressed {
			switch key.String() {
			case "esc":
				d.editing = ""
				d.input = textinput.Model{}
				return d, nil
			case "enter":
				name := d.editing
				value := strings.TrimSpace(d.input.Value())
				if name != "Collect link" && name != "API key" && strings.Contains(value, "?t=") && strings.Contains(value, "#") {
					d.status = "Use the masked Collect link field."
					d.editing = ""
					d.input = textinput.Model{}
					return d, nil
				}
				if value != d.values[name] {
					switch name {
					case "Server URL":
						delete(d.values, "API key")
					case "Self-hosted API":
						delete(d.values, "Collect link")
						delete(d.values, "Link file")
						delete(d.values, "Storage origins")
					case "Source folder", "Output folder":
						d.counts = nil
					}
				}
				if name == "Collect link" {
					delete(d.values, "Link file")
				}
				d.values[name] = value
				d.editing = ""
				d.input = textinput.Model{}
				d.status = "Updated for this session."
				return d, nil
			}
		}
		var cmd tea.Cmd
		d.input, cmd = d.input.Update(msg)
		return d, cmd
	}
	if !pressed || key.Paste {
		return d, nil
	}
	if d.confirm != "" {
		action := d.confirm
		d.confirm = ""
		if key.String() == "y" {
			return d, d.start(action)
		}
		return d, nil
	}
	rows := d.rows()
	switch key.String() {
	case "q", "ctrl+c", "esc":
		return d, tea.Quit
	case "up", "k", "shift+tab":
		d.cursor = (d.cursor + len(rows) - 1) % len(rows)
	case "down", "j", "tab":
		d.cursor = (d.cursor + 1) % len(rows)
	case "r":
		return d, d.start("scan")
	case "enter":
		label := rows[d.cursor].label
		switch label {
		case "Destination":
			if d.provider == "ente" {
				d.provider = "immich"
			} else {
				d.provider = "ente"
			}
		case "Device":
			devices := []string{"PC", "SteamDeck", "PS4", "PS5", "SwitchLite", "Switch2"}
			for i, name := range devices {
				if name == d.device {
					d.device = devices[(i+1)%len(devices)]
					break
				}
			}
			d.counts = nil
			if d.steam() {
				return d, d.start("scan")
			}
			d.status = "Set source and output folders, then refresh."
		case "Advanced":
			d.advanced = !d.advanced
		case "Refresh scan":
			return d, d.start("scan")
		case "Include existing media":
			return d, d.start("all")
		case "Only new media":
			d.confirm = "new"
		case "Sync all":
			d.confirm = "sync"
		case "Recheck and upload all":
			d.confirm = "recheck"
		default:
			d.editing = label
			d.input = textinput.New()
			d.input.Width = max(10, d.width-8)
			d.input.CharLimit = 2048
			if label == "API key" || label == "Collect link" {
				d.input.EchoMode = textinput.EchoPassword
			} else {
				d.input.SetValue(d.values[label])
			}
			return d, d.input.Focus()
		}
	}
	return d, nil
}

func cleanUI(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func (d *dashboard) View() string {
	accent := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81"))
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	selected := lipgloss.NewStyle().Background(lipgloss.Color("24")).Foreground(lipgloss.Color("231")).Bold(true)
	w := d.width
	lines := []string{accent.Render(" ◆  Game Media Sync") + "    " + dim.Render("LOCAL LIBRARY"), ""}
	for _, s := range d.counts {
		lines = append(lines, fmt.Sprintf("   %-14s %4d new   %4d total", s.Kind, s.New, s.Total))
	}
	lines = append(lines, dim.Render(strings.Repeat("─", w)))
	for i, row := range d.rows() {
		line := ansi.Truncate(fmt.Sprintf("   %-25s %s", row.label, cleanUI(row.value)), w, "…")
		if i == d.cursor {
			line = selected.Width(w).Render(" › " + strings.TrimPrefix(line, "   "))
		}
		lines = append(lines, line)
	}
	lines = append(lines, dim.Render(strings.Repeat("─", w)))
	status := cleanUI(d.status)
	switch {
	case d.editing != "":
		status = d.editing + "  " + d.input.View()
	case d.confirm == "new":
		status = "Skip all current media without uploading?  y / n"
	case d.confirm == "sync":
		status = "Upload pending captures to " + d.provider + "?  y / n"
	case d.confirm == "recheck":
		status = "Send ALL captures, including skips, to " + d.provider + "?  y / n"
	case d.first() && status == "":
		status = "Choose once. Shared history applies to both destinations."
	case status == "":
		status = "Ready · Changes to settings last for this session."
	}
	lines = append(lines, lipgloss.NewStyle().Width(w).Render(status))
	if d.provider == "ente" {
		lines = append(lines, dim.Render("Collect links allow album reads and uploads."))
	}
	if !d.busy {
		lines = append(lines, dim.Render("↑ ↓ move   enter select   r refresh   q quit"))
	}
	return lipgloss.NewStyle().Padding(1, 2).Render(strings.Join(lines, "\n"))
}
