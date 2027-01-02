package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/joho/godotenv"
)

func available(tool string) bool {
	_, err := exec.LookPath(tool)
	return err == nil
}

// Desktop builds register the terminal UI. Decky uses JSON commands only.
var desktopUI func() error

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	usage := errors.New("usage: gmedia tui|steam|steam-clips|playstation|switch [--provider immich|ente] [--platform NAME] [--title GAME] [--source DIR] [--output DIR] [--no-upload] [--scan] [--json]")
	if desktopUI != nil && (len(args) == 0 || len(args) == 1 && args[0] == "tui") {
		if os.Getenv("DECKY_PLUGIN_RUNTIME_DIR") == "" {
			godotenv.Load()
			return desktopUI()
		}
	}
	if len(args) == 0 {
		return usage
	}
	if args[0] == "--help" || args[0] == "-h" {
		fmt.Println(usage)
		return nil
	}
	for _, arg := range args {
		if strings.Contains(arg, "://") && strings.ContainsAny(arg, "?#") {
			return errors.New("pass Collect links via ENTE_LINK_FILE only")
		}
	}
	o := options{kind: args[0]}
	var provider string
	flags := flag.NewFlagSet("gmedia "+o.kind, flag.ContinueOnError)
	flags.StringVar(&o.initial, "initial-sync", "", "initialize shared history without uploading: all or new")
	flags.BoolVar(&o.recheck, "recheck", false, "bypass local history for the selected destination")
	flags.StringVar(&provider, "provider", "", "immich (default) or ente")
	flags.StringVar(&o.platform, "platform", "", "SteamDeck, PC, PS4, PS5, SwitchLite or Switch2")
	flags.StringVar(&o.title, "title", "", "override game title for this batch")
	flags.StringVar(&o.source, "source", "", "PlayStation or Switch source folder")
	flags.StringVar(&o.output, "output", "", "save processed files here")
	flags.BoolVar(&o.export, "no-upload", false, "export without uploading")
	flags.BoolVar(&o.scan, "scan", false, "count pending media without syncing")
	flags.BoolVar(&o.json, "json", false, "emit JSON lines for Decky")
	if err := flags.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return usage
	}
	if os.Getenv("DECKY_PLUGIN_RUNTIME_DIR") == "" {
		godotenv.Load()
	}
	switch o.kind {
	case "ente-probe", "ente-revoked", "ente-verify":
		c, err := loadEnte()
		if err != nil {
			return err
		}
		if o.kind == "ente-verify" {
			if err := c.verify(o.source); err != nil {
				return err
			}
			fmt.Println("verified")
			return nil
		}
		err = c.open()
		if o.kind == "ente-revoked" {
			if !errors.Is(err, errLinkDisabled) {
				return errors.New("could not confirm Ente link revocation")
			}
			fmt.Println("disabled")
			return nil
		}
		if err != nil {
			return err
		}
		fmt.Printf("active api=%s albumID=%d\n", c.api, c.id)
		return nil
	case "steam":
		o.kind = "screenshots"
	case "steam-clips":
		o.kind = "clips"
	case "playstation":
		o.kind = "ps5" // retain existing discovery and tracker names
		fallthrough
	case "ps5", "switch":
		if err := o.consolePaths(); err != nil {
			return err
		}
	case "dependencies":
		return json.NewEncoder(os.Stdout).Encode(map[string]bool{
			"ffmpeg": available("ffmpeg"), "ffprobe": available("ffprobe"), "exiftool": available(exiftool()),
		})
	default:
		return usage
	}
	provider = cmp.Or(provider, os.Getenv("GMEDIA_PROVIDER"), "immich")
	if (o.initial != "" || o.recheck) && (o.export || (o.initial != "" && (o.scan || o.recheck))) {
		return errors.New("use --initial-sync or --recheck separately from local export")
	}
	if o.export && o.output == "" {
		fmt.Println("Nothing to do: --no-upload without --output")
		return nil
	}
	var err error
	if o.platform == "" && (o.kind == "screenshots" || o.kind == "clips") {
		o.platform = os.Getenv("STEAM_PLATFORM")
	}
	o.platform, err = platformFor(o.kind, o.platform)
	if err != nil {
		return err
	}
	upload := !o.scan && !o.export && o.initial == ""
	switch provider {
	case "immich":
		if upload {
			server := immich{os.Getenv("IMMICH_SERVER_URL"), os.Getenv("IMMICH_API_KEY")}
			if server.url == "" || server.key == "" {
				return errors.New("set IMMICH_SERVER_URL and IMMICH_API_KEY")
			}
			o.server = server
		}
	case "ente":
		if upload {
			c, err := loadEnte()
			if err != nil {
				return err
			}
			c.tags = os.Getenv("ENTE_TAGS")
			o.server = c
		}
	default:
		return errors.New("unknown provider, choose immich or ente")
	}
	s, err := o.sync()
	if err != nil {
		return err
	}
	if o.json {
		return json.NewEncoder(os.Stdout).Encode(s)
	}
	if o.scan {
		fmt.Printf("%d new / %d total\n", s.New, s.Total)
	} else {
		fmt.Println(s.Message)
	}
	if s.Failed > 0 {
		return errors.New("sync incomplete")
	}
	return nil
}

func (o *options) consolePaths() error {
	if o.source == "" || o.output == "" {
		return errors.New("--source and --output are required")
	}
	source, sourceErr := filepath.Abs(o.source)
	output, outputErr := filepath.Abs(o.output)
	if err := errors.Join(sourceErr, outputErr); err != nil {
		return err
	}
	o.source, o.output = source, output
	rel, err := filepath.Rel(o.source, o.output)
	if err == nil && filepath.IsLocal(rel) {
		return errors.New("choose an output outside the source folder")
	}
	return nil
}
