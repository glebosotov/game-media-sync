package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/joho/godotenv"
)

func available(tool string) bool {
	_, err := exec.LookPath(tool)
	return err == nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	usage := errors.New("usage: gmedia steam|steam-clips|ps5|switch [--source DIR] [--output DIR] [--no-upload] [--scan] [--json]")
	if len(args) == 0 {
		return usage
	}
	if args[0] == "--help" || args[0] == "-h" {
		fmt.Println(usage)
		return nil
	}
	o := options{kind: args[0]}
	flags := flag.NewFlagSet("gmedia "+o.kind, flag.ContinueOnError)
	flags.StringVar(&o.source, "source", "", "PS5 or Switch source folder")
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
	case "steam":
		o.kind = "screenshots"
	case "steam-clips":
		o.kind = "clips"
	case "ps5", "switch":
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
	case "dependencies":
		return json.NewEncoder(os.Stdout).Encode(map[string]bool{
			"ffmpeg": available("ffmpeg"), "exiftool": available(exiftool()),
		})
	default:
		return usage
	}
	if o.export && o.output == "" {
		fmt.Println("Nothing to do: --no-upload without --output")
		return nil
	}
	if !o.scan && !o.export {
		o.server = immich{os.Getenv("IMMICH_SERVER_URL"), os.Getenv("IMMICH_API_KEY")}
		if o.server.url == "" || o.server.key == "" {
			return errors.New("set IMMICH_SERVER_URL and IMMICH_API_KEY")
		}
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
