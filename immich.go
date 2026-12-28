package main

import (
	"bytes"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type immich struct{ url, key string }

func (c immich) upload(path string, created time.Time) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha1.New()
	size, err := io.Copy(hash, f)
	if err != nil {
		return "", err
	}
	// Buffer just the multipart framing. Stream the file with a known Content-Length.
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	stamp := created.UTC().Format(time.RFC3339Nano)
	writer.WriteField("fileCreatedAt", stamp)
	writer.WriteField("fileModifiedAt", stamp)
	writer.WriteField("filename", filepath.Base(path))
	if _, err = writer.CreateFormFile("assetData", filepath.Base(path)); err != nil {
		return "", err
	}
	split := body.Len()
	writer.Close()
	file := io.NewSectionReader(f, 0, size)
	stream := io.MultiReader(bytes.NewReader(body.Bytes()[:split]), file, bytes.NewReader(body.Bytes()[split:]))
	base := strings.TrimSuffix(strings.TrimRight(c.url, "/"), "/api")
	req, err := http.NewRequest("POST", base+"/api/assets", stream)
	if err != nil {
		return "", err
	}
	req.ContentLength = size + int64(body.Len())
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("x-api-key", c.key)
	req.Header.Set("x-immich-checksum", fmt.Sprintf("%x", hash.Sum(nil)))
	client := http.Client{Timeout: 30 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 && res.StatusCode != 201 {
		return "", fmt.Errorf("upload to Immich: %s", res.Status)
	}
	var result struct{ ID, Status string }
	if err = json.NewDecoder(res.Body).Decode(&result); err != nil {
		return "", err
	}
	if result.ID == "" || (result.Status != "created" && result.Status != "duplicate") {
		return "", fmt.Errorf("unexpected Immich response (status %q)", result.Status)
	}
	return result.Status, nil
}
