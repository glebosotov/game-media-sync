package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mr-tron/base58"
	"golang.org/x/crypto/nacl/secretbox"
)

// A Collect link is a read/write album capability. Never fetch the URL or
// include the link, request bodies, signed URLs or transport errors in logs.
type ente struct {
	api, token, prefix string
	storage            map[string]bool
	key                [32]byte
	client             *http.Client
	id, since          int64
	entries            map[int64]enteHashes
	tags               string
}

type enteHashes struct {
	Source string `json:"gmediaOriginalSHA256,omitempty"`
	Hash   string `json:"hash"`
}

var errEnteData = errors.New("invalid or unauthenticated Ente response")
var errLinkDisabled = errors.New("disabled Ente link")

func origin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("expected HTTPS origin without path or credentials")
	}
	return strings.ToLower(u.Host), nil
}

func newEnte(api, storage, link string) (*ente, error) {
	bad := errors.New("invalid Ente Collect link")
	if len(link) > 1024 {
		return nil, bad
	}
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || !strings.HasPrefix(u.RawQuery, "t=") {
		return nil, bad
	}
	// Do not infer the API from an arbitrary link or forward self-hosted
	// credentials to the public service. Cloud hosts match Ente's uploader.
	if api == "" {
		switch strings.ToLower(u.Host) {
		case "albums.ente.com", "albums.ente.io":
			api = "https://api.ente.com"
		default:
			return nil, errors.New("set the self-hosted Ente API URL for this link")
		}
	}
	host, err := origin(api)
	if err != nil {
		return nil, err
	}
	if storage == "" {
		if host != "api.ente.com" {
			return nil, errors.New("set storage origins for self-hosted Ente in Advanced or ENTE_STORAGE_ORIGINS")
		}
		storage = "https://ente-prod-eu.s3.eu-central-003.backblazeb2.com,https://ente-prod-v3.s3.eu-central-2.wasabisys.com"
	}
	c := &ente{api: "https://" + host, storage: map[string]bool{}, entries: map[int64]enteHashes{},
		client: &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for _, raw := range strings.Split(storage, ",") {
		h, err := origin(raw)
		if err != nil {
			return nil, err
		}
		c.storage[h] = true
	}
	c.token = strings.TrimPrefix(u.RawQuery, "t=")
	if len(c.token) == 0 || len(c.token) > 128 || strings.Trim(c.token, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
		return nil, bad
	}
	k, err := base58.Decode(u.Fragment)
	if err != nil || len(k) != 32 {
		return nil, bad
	}
	copy(c.key[:], k)
	// Unresolved writes belong to this album, even when the link token rotates.
	sum := sha256.Sum256(append([]byte(c.api+"\x00"), k...))
	c.prefix = fmt.Sprintf("ente_%x_", sum[:16])
	return c, nil
}

func readLink(path string) (string, error) {
	var reader io.Reader = os.Stdin
	if path != "-" {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return "", errors.New("set ENTE_LINK_FILE to a private file (0600) or - for stdin")
		}
		f, err := os.Open(path)
		if err != nil {
			return "", errors.New("cannot open Ente link file")
		}
		defer f.Close()
		reader = f
	}
	raw, err := io.ReadAll(io.LimitReader(reader, 1025))
	if err != nil {
		return "", errors.New("cannot read Ente link")
	}
	return string(raw), nil
}
func loadEnte() (*ente, error) {
	link, err := readLink(os.Getenv("ENTE_LINK_FILE"))
	if err != nil {
		return nil, err
	}
	return newEnte(os.Getenv("ENTE_API_URL"), os.Getenv("ENTE_STORAGE_ORIGINS"), link)
}

func (c *ente) verify(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	hash, err := contentHash(f)
	if err != nil {
		return err
	}
	found, err := c.duplicate(enteHashes{Hash: hash})
	if err != nil {
		return err
	}
	if !found {
		return errors.New("download does not match an Ente album hash")
	}
	return nil
}

type enteHTTPError int

func (e enteHTTPError) Error() string {
	return fmt.Sprintf("transfer to Ente failed (HTTP %d)", int(e))
}

func (c *ente) request(method, target string, body []byte, headers http.Header) ([]byte, http.Header, error) {
	req, err := http.NewRequest(method, target, bytes.NewReader(body))
	if err != nil {
		return nil, nil, errors.New("invalid Ente endpoint")
	}
	for name, values := range headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	res, err := c.client.Do(req)
	if err != nil {
		return nil, nil, errors.New("connection to Ente failed")
	}
	defer res.Body.Close()
	limit := int64(2 << 20)
	if method == "GET" {
		limit = 32 << 20
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, nil, errEnteData
	}
	if res.StatusCode == 410 && method == "GET" {
		var result struct{ Code string }
		if json.Unmarshal(data, &result) == nil && result.Code == "LINK_DISABLED" {
			return nil, nil, errLinkDisabled
		}
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, nil, enteHTTPError(res.StatusCode)
	}
	return data, res.Header, nil
}

func (c *ente) museum(route string, in, out any) error {
	method := "GET"
	var body []byte
	if in != nil {
		method = "POST"
		var err error
		body, err = json.Marshal(in)
		if err != nil {
			return errEnteData
		}
	}
	data, _, err := c.request(method, c.api+"/public-collection/"+route, body, http.Header{
		"X-Auth-Access-Token": {c.token}, "X-Client-Package": {"io.ente.albums.web"}, "Content-Type": {"application/json"},
	})
	if err != nil {
		return err
	}
	if json.Unmarshal(data, out) != nil {
		return errEnteData
	}
	return nil
}

func (c *ente) open() error {
	var info struct {
		Collection struct {
			ID                                 int64
			EncryptedName, NameDecryptionNonce []byte
			PublicURLs                         []struct{ EnableCollect, PasswordEnabled, RequireApproval bool }
		}
	}
	if err := c.museum("info", nil, &info); err != nil {
		return err
	}
	a := info.Collection
	if a.ID <= 0 || len(a.PublicURLs) != 1 || len(a.NameDecryptionNonce) != 24 {
		return errEnteData
	}
	flags := a.PublicURLs[0]
	if !flags.EnableCollect || flags.PasswordEnabled || flags.RequireApproval {
		return errors.New("need an upload-enabled Ente link without password or guest approval")
	}
	if _, ok := secretbox.Open(nil, a.EncryptedName, (*[24]byte)(a.NameDecryptionNonce), &c.key); !ok {
		return errEnteData
	}
	c.id = a.ID
	return nil
}

func (c *ente) refresh() error {
	if c.id == 0 {
		if err := c.open(); err != nil {
			return err
		}
	}
	for {
		var page struct {
			HasMore bool
			Diff    []struct {
				ID, CollectionID, UpdationTime   int64
				IsDeleted                        bool
				EncryptedKey, KeyDecryptionNonce []byte
				Metadata                         json.RawMessage
			}
		}
		if err := c.museum(fmt.Sprintf("diff?sinceTime=%d", c.since), nil, &page); err != nil {
			return err
		}
		if page.Diff == nil {
			return errEnteData
		}
		latest := c.since
		for _, item := range page.Diff {
			latest = max(latest, item.UpdationTime)
			if item.IsDeleted {
				delete(c.entries, item.ID)
				continue
			}
			if item.ID <= 0 || item.CollectionID != c.id || len(item.KeyDecryptionNonce) != 24 {
				return errEnteData
			}
			key, ok := secretbox.Open(nil, item.EncryptedKey, (*[24]byte)(item.KeyDecryptionNonce), &c.key)
			if !ok || len(key) != 32 {
				return errEnteData
			}
			var hashes enteHashes
			// Museum tombstones have encryptedData="-", not Base64.
			var blob enteBlob
			if json.Unmarshal(item.Metadata, &blob) != nil {
				return errEnteData
			}
			if err := blob.decode(key, &hashes); err != nil {
				return err
			}
			c.entries[item.ID] = hashes
		}
		if page.HasMore && latest <= c.since {
			return errEnteData
		}
		c.since = latest
		if !page.HasMore {
			return nil
		}
	}
}

func (c *ente) duplicate(h enteHashes) (bool, error) {
	if err := c.refresh(); err != nil {
		return false, err
	}
	for _, other := range c.entries {
		if h.Hash == other.Hash || (h.Source != "" && h.Source == other.Source) {
			return true, nil
		}
	}
	return false, nil
}

type enteFile struct {
	CollectionID int64      `json:"collectionID"`
	EncryptedKey []byte     `json:"encryptedKey"`
	Nonce        []byte     `json:"keyDecryptionNonce"`
	File         enteObject `json:"file"`
	Thumbnail    enteObject `json:"thumbnail"`
	Metadata     enteBlob   `json:"metadata"`
	Magic        struct {
		Version int    `json:"version"`
		Count   int    `json:"count"`
		Data    []byte `json:"data"`
		Header  []byte `json:"header"`
	} `json:"pubMagicMetadata"`
}

func (c *ente) upload(path string, m media) (string, error) {
	src, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return "", err
	}
	if err = checkEnteSize(info.Size()); err != nil {
		return "", err
	}
	hashes, err := fileHashes(src, m.path)
	if err != nil {
		return "", err
	}
	identity := hashes.Source
	if identity == "" {
		identity = hashes.Hash
	}
	pending := c.prefix + fmt.Sprintf("%x", sha256.Sum256([]byte(identity))) + ".pending"
	if dup, err := c.duplicate(hashes); err != nil {
		return "", err
	} else if dup {
		if err := os.Remove(pending); err != nil && !os.IsNotExist(err) {
			return "", err
		}
		return "duplicate", nil
	}
	if _, err = os.Stat(pending); !os.IsNotExist(err) {
		return "", fmt.Errorf("previous Ente submission uncertain, check the album before clearing %s", pending)
	}

	thumb, video, duration, err := preview(path)
	if err != nil {
		return "", err
	}
	var key [32]byte
	var nonce [24]byte
	rand.Read(key[:])
	rand.Read(nonce[:])
	msg := enteFile{CollectionID: c.id, EncryptedKey: secretbox.Seal(nil, key[:], &nonce, &c.key), Nonce: nonce[:]}
	meta := struct {
		enteHashes
		Title            string `json:"title"`
		CreationTime     int64  `json:"creationTime"`
		ModificationTime int64  `json:"modificationTime"`
		FileType         int    `json:"fileType"`
		Duration         int    `json:"duration,omitempty"`
	}{hashes, filepath.Base(path), m.created.UnixMicro(), info.ModTime().UnixMicro(), video, duration}
	msg.Metadata, err = encryptJSON(key[:], meta)
	if err != nil {
		return "", err
	}
	camera := platforms[m.platform]
	caption := strings.TrimSpace(m.game + "\n" + strings.ReplaceAll(c.tags, "{platform}", m.platform))
	fields := map[string]string{"cameraModel": camera.model}
	if camera.maker != "" {
		fields["cameraMake"] = camera.maker
	}
	if caption != "" {
		fields["caption"] = caption
	}
	magic, err := encryptJSON(key[:], fields)
	if err != nil {
		return "", err
	}
	msg.Magic.Version = 1
	msg.Magic.Count = len(fields)
	msg.Magic.Data = magic.Data
	msg.Magic.Header = magic.Header
	msg.File, err = c.putEncrypted(src, info.Size(), key[:])
	if err != nil {
		return "", err
	}
	msg.Thumbnail, err = c.putEncrypted(bytes.NewReader(thumb), int64(len(thumb)), key[:])
	if err != nil {
		return "", err
	}
	if dup, err := c.duplicate(hashes); err != nil || dup {
		return "duplicate", err
	}
	// A lost response must not trigger a second create. The next sync checks
	// the album diff before consulting this local marker.
	marker, err := os.OpenFile(pending, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", errors.New("cannot reserve Ente submission")
	}
	if err = marker.Close(); err != nil {
		return "", err
	}
	var result struct{ ID, CollectionID int64 }
	if err = c.museum("file", msg, &result); err != nil || result.ID <= 0 || result.CollectionID != c.id {
		// Only discard the reservation on a definite rejection. Timeouts,
		// malformed success replies and 5xx may follow a committed write.
		var status enteHTTPError
		if errors.As(err, &status) {
			switch status {
			case 400, 401, 403, 404, 410, 413, 415, 422, 429:
				return "", errors.Join(err, os.Remove(pending))
			}
		}
		return "", fmt.Errorf("status of Ente submission uncertain, verify the album before clearing %s", pending)
	}
	c.entries[result.ID] = hashes
	if err = os.Remove(pending); err != nil {
		return "", err
	}
	return "created", nil
}
