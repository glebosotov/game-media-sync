package main

import (
	"encoding/json"
	"html"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

type gameNames map[string]string

const cacheFile = "steam_app_cache.json"

func (names gameNames) resolve(id string) string {
	if name, ok := names[id]; ok {
		return name
	}
	name := lookup(id)
	names[id] = name
	if name != "" {
		saveJSON(cacheFile, names)
	}
	return name
}

func loadNames() gameNames {
	data, _ := os.ReadFile(cacheFile)
	var names gameNames
	if json.Unmarshal(data, &names) != nil || names == nil {
		return gameNames{}
	}
	maps.DeleteFunc(names, func(_, name string) bool { return name == "" })
	return names
}

var steamTitle = regexp.MustCompile(`(?is)<title>(.*?)\s*(?:·|- SteamDB)`)

func lookup(id string) string {
	client := http.Client{Timeout: 5 * time.Second}
	res, err := client.Get("https://store.steampowered.com/api/appdetails?cc=us&l=en&appids=" + id)
	if err == nil {
		defer res.Body.Close()
		var apps map[string]struct{ Data struct{ Name string } }
		if json.NewDecoder(res.Body).Decode(&apps) == nil && apps[id].Data.Name != "" {
			return apps[id].Data.Name
		}
	}
	res, err = client.Get("https://steamdb.info/app/" + id + "/")
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return ""
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	title := steamTitle.FindSubmatch(body)
	if title == nil {
		return ""
	}
	return strings.TrimSpace(html.UnescapeString(string(title[1])))
}
