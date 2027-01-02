package main

import (
	"bytes"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mr-tron/base58"
	"github.com/openziti/secretstream"
	"golang.org/x/crypto/nacl/secretbox"
)

func TestEnteSodium(t *testing.T) {
	// One final secretstream frame produced by libsodium via PyNaCl, key 00..1f.
	var key [32]byte
	for i := range key {
		key[i] = byte(i)
	}
	data, _ := base64.StdEncoding.DecodeString("9MxboOmDSpwOzpABq0Qr1fsU3oqbSFd3nYfiBAioVlnOVw==")
	header, _ := base64.StdEncoding.DecodeString("LxdvFbwOQU6cEDll5ka7+FcjGMWuxGqd")
	blob := enteBlob{data, header}
	var fields enteHashes
	if err := blob.decode(key[:], &fields); err != nil || fields.Hash != "check" {
		t.Fatal(err)
	}
	blob.Data[0] ^= 1
	if blob.decode(key[:], &fields) == nil {
		t.Fatal("accepted altered metadata")
	}
	blob.Header = nil
	if blob.decode(key[:], &fields) == nil {
		t.Fatal("accepted missing header")
	}
	for _, size := range []int64{0, 10<<30 - 1, 10 << 30} {
		if checkEnteSize(size) == nil {
			t.Fatal("size accepted", size)
		}
	}
}

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const testAPI = "https://api.example.org:8443"
const testStore = "https://objects.example.org"

type albumFixture struct {
	objects                      map[string][]byte
	file                         *enteFile
	posts                        int
	reject                       int
	lost, failComplete, disabled bool
}

func (a *albumFixture) client(t *testing.T) *ente {
	t.Helper()
	var key [32]byte
	for i := range key {
		key[i] = byte(i)
	}
	const token = "TESTTOKEN"
	fragment := base58.Encode(key[:])
	c, err := newEnte(testAPI, testStore, "https://share.example.org/?t="+token+"#"+fragment)
	if err != nil {
		t.Fatal(err)
	}
	if a.objects == nil {
		a.objects = map[string][]byte{}
	}
	c.tags = "#captures #{platform} #test"
	c.client.Transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
			r.Body.Close()
		}
		if strings.Contains(r.URL.String(), fragment) || bytes.Contains(body, []byte(fragment)) || strings.Contains(fmt.Sprint(r.Header), fragment) {
			t.Fatal("fragment escaped client")
		}
		res := &http.Response{StatusCode: 200, Header: make(http.Header)}
		var output any
		if r.URL.Host == "objects.example.org" {
			if r.Header.Get("X-Auth-Access-Token") != "" || r.URL.RawQuery == "" {
				t.Fatal("bad storage headers")
			}
			if r.Method == "PUT" {
				sum := md5.Sum(body)
				if r.Header.Get("Content-MD5") != base64.StdEncoding.EncodeToString(sum[:]) {
					t.Fatal("checksum")
				}
				a.objects[r.URL.Path] = append(a.objects[r.URL.Path], body...)
				res.Header.Set("ETag", `"etag"`)
				res.Body = http.NoBody
			} else {
				if !bytes.Contains(body, []byte("<PartNumber>2</PartNumber>")) {
					t.Fatal("missing part")
				}
				xml := "<CompleteMultipartUploadResult/>"
				if a.failComplete {
					xml = "<Error/>"
				}
				res.Body = io.NopCloser(strings.NewReader(xml))
			}
			return res, nil
		}
		if r.URL.Host != "api.example.org:8443" || r.Header.Get("X-Auth-Access-Token") != token || r.Header.Get("X-Auth-Token") != "" {
			t.Fatal("invalid destination or credentials")
		}
		switch r.URL.Path {
		case "/public-collection/info":
			var nonce [24]byte
			name := secretbox.Seal(nil, []byte("Arbitrary album"), &nonce, &key)
			output = map[string]any{"collection": map[string]any{"id": 11, "encryptedName": name, "nameDecryptionNonce": nonce[:], "publicURLs": []any{map[string]bool{"enableCollect": true}}}}
			if a.disabled {
				res.StatusCode = 410
				output = map[string]string{"code": "LINK_DISABLED"}
			}
		case "/public-collection/diff":
			changes := []any{map[string]any{"id": 99, "isDeleted": true, "metadata": map[string]string{"encryptedData": "-"}}}
			if a.file != nil && r.URL.Query().Get("sinceTime") == "0" {
				changes = append(changes, struct {
					*enteFile
					ID, UpdationTime int
				}{a.file, 12, 100})
			}
			output = map[string]any{"diff": changes, "hasMore": false}
		case "/public-collection/upload-url", "/public-collection/multipart-upload-url":
			obj := fmt.Sprintf("/object%d", len(a.objects))
			target := testStore + obj + "?signature=test"
			output = map[string]any{"objectKey": obj, "url": target, "partURLs": []string{target + "1", target + "2"}, "completeURL": target}
		case "/public-collection/file":
			a.posts++
			if a.reject != 0 {
				res.StatusCode = a.reject
				break
			}
			if bytes.Contains(body, []byte("Example")) {
				t.Fatal("plaintext caption")
			}
			if a.lost {
				return nil, errors.New("secret transport detail")
			}
			if err := json.Unmarshal(body, &a.file); err != nil {
				t.Fatal(err)
			}
			output = map[string]int{"id": 12, "collectionID": 11}
		default:
			t.Fatal("unexpected route")
		}
		data, err := json.Marshal(output)
		if err != nil {
			t.Fatal(err)
		}
		res.Body = io.NopCloser(bytes.NewReader(data))
		return res, nil
	})
	return c
}

func decryptObject(t *testing.T, a *albumFixture, obj enteObject, key []byte) []byte {
	t.Helper()
	data := a.objects[obj.Key]
	if int64(len(data)) != obj.Size {
		t.Fatal("ciphertext length")
	}
	stream, err := secretstream.NewDecryptor(key, obj.Header)
	if err != nil {
		t.Fatal(err)
	}
	var result []byte
	for len(data) > 0 {
		n := min(len(data), enteChunk+secretstream.StreamABytes)
		block, tag, err := stream.Pull(data[:n])
		if err != nil || (tag == secretstream.TagFinal) != (len(data) == n) {
			t.Fatal("invalid frame", err)
		}
		result = append(result, block...)
		data = data[n:]
	}
	return result
}

func TestEnteMultipart(t *testing.T) {
	a := &albumFixture{}
	c := a.client(t)
	input := bytes.Repeat([]byte{123}, entePart)
	obj, err := c.putEncrypted(bytes.NewReader(input), int64(len(input)), c.key[:])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(input, decryptObject(t, a, obj, c.key[:])) {
		t.Fatal("multipart round trip")
	}
	a.failComplete = true
	if _, err = c.putEncrypted(bytes.NewReader(input), int64(len(input)), c.key[:]); err == nil {
		t.Fatal("accepted S3 error in HTTP 200")
	}
}

func TestEnteSync(t *testing.T) {
	if !available("ffmpeg") {
		t.Skip("requires ffmpeg")
	}
	t.Chdir(t.TempDir())
	a := &albumFixture{}
	c := a.client(t)
	const path = "test.jpg"
	if err := runTool("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=160x90", "-frames:v", "1", path); err != nil {
		t.Fatal(err)
	}
	m := media{path: path, game: "Example® Game™", platform: "PS4", created: time.Unix(1710000000, 0)}
	if status, err := c.upload(path, m); err != nil || status != "created" {
		t.Fatal(status, err)
	}
	msg := a.file
	key, ok := secretbox.Open(nil, msg.EncryptedKey, (*[24]byte)(msg.Nonce), &c.key)
	if !ok {
		t.Fatal("key")
	}
	raw, _ := os.ReadFile(path)
	if !bytes.Equal(raw, decryptObject(t, a, msg.File, key)) || len(decryptObject(t, a, msg.Thumbnail, key)) == 0 {
		t.Fatal("bad file or thumbnail")
	}
	var fields map[string]string
	if err := (enteBlob{msg.Magic.Data, msg.Magic.Header}).decode(key, &fields); err != nil || fields["caption"] != "Example® Game™\n#captures #PS4 #test" || fields["cameraModel"] != "PlayStation 4" {
		t.Fatal(fields, err)
	}
	var metadata struct {
		CreationTime int64
		Hash         string
	}
	if err := msg.Metadata.decode(key, &metadata); err != nil || metadata.CreationTime != m.created.UnixMicro() || metadata.Hash == "" {
		t.Fatal("metadata", err)
	}
	second := a.client(t)
	if status, err := second.upload(path, m); err != nil || status != "duplicate" || a.posts != 1 {
		t.Fatal(status, err)
	}
	if err := second.verify(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, 1), 0600); err != nil {
		t.Fatal(err)
	}
	if second.verify(path) == nil {
		t.Fatal("verified changed file")
	}
	a.reject = 403
	if _, err := second.upload(path, m); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatal("missing explicit rejection", err)
	}
	a.reject = 0
	a.lost = true
	for range 2 {
		if _, err := second.upload(path, m); err == nil || !strings.Contains(err.Error(), "uncertain") || strings.Contains(err.Error(), "secret") {
			t.Fatal(err)
		}
	}
	if a.posts != 3 {
		t.Fatal("blind retry")
	}
	markers, _ := filepath.Glob("*.pending")
	if len(markers) != 1 {
		t.Fatal(markers)
	}
	hash, err := contentHash(bytes.NewReader(append(raw, 1)))
	if err != nil {
		t.Fatal(err)
	}
	second.entries[23] = enteHashes{Hash: hash}
	if status, err := second.upload(path, m); err != nil || status != "duplicate" {
		t.Fatal(status, err)
	}
	if _, err = os.Stat(markers[0]); !os.IsNotExist(err) {
		t.Fatal("stale marker", err)
	}
}

func TestEnteGuards(t *testing.T) {
	a := &albumFixture{disabled: true}
	c := a.client(t)
	if !errors.Is(c.open(), errLinkDisabled) {
		t.Fatal("revocation not detected")
	}
	if _, _, err := c.storageRequest("https://untrusted.example.org/?sig=private", nil, ""); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("storage allowlist")
	}
	for _, bad := range []string{"http://example.org", "https://user@example.org", "https://example.org/path", "https://example.org/?token=test"} {
		if _, err := origin(bad); err == nil {
			t.Fatal("invalid origin")
		}
	}
	if _, err := platformFor("ps5", "SwitchLite"); err == nil {
		t.Fatal("wrong platform")
	}
	if _, err := newEnte(testAPI, testStore, "https://share.example.org/?t=token#invalid"); err == nil {
		t.Fatal("invalid key")
	}
}

func TestEnteMedia(t *testing.T) {
	if !available("ffmpeg") || !available("ffprobe") || !available("exiftool") {
		t.Skip("requires ffmpeg, ffprobe and exiftool")
	}
	t.Chdir(t.TempDir())
	for _, tc := range []struct{ ext, platform, codec string }{{"mp4", "PS5", "mpeg4"}, {"webm", "PS4", "libvpx-vp9"}, {"mov", "SwitchLite", "mpeg4"}} {
		t.Run(tc.ext, func(t *testing.T) {
			path := "source." + tc.ext
			if err := runTool("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=160x90:r=5", "-f", "lavfi", "-i", "sine=frequency=310", "-t", "1", "-c:v", tc.codec, path); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(path)
			m := media{path: path, game: "Example® Game™", platform: tc.platform, created: time.Unix(1710000000, 0)}
			dest := "output." + tc.ext
			if err := m.metadata("test", dest); err != nil {
				t.Fatal(err)
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(before, after) {
				t.Fatal("source changed")
			}
			hash := func(path string) string {
				data, err := mediaCommand(t.Context(), "ffmpeg", "-v", "error", "-i", path, "-map", "0:v", "-map", "0:a", "-c", "copy", "-f", "streamhash", "-hash", "sha256", "-").Output()
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			if hash(path) != hash(dest) {
				t.Fatal("media streams changed")
			}
			a := &albumFixture{}
			if status, err := a.client(t).upload(dest, m); err != nil || status != "created" {
				t.Fatal(status, err)
			}
		})
	}
}

func TestCloudDefaults(t *testing.T) {
	link := "https://albums.ente.com/?t=EXAMPLE#" + base58.Encode(make([]byte, 32))
	c, err := newEnte("", "", link)
	if err != nil || c.api != "https://api.ente.com" || !c.storage["ente-prod-v3.s3.eu-central-2.wasabisys.com"] {
		t.Fatal("cloud defaults", err)
	}
	custom := strings.Replace(link, "albums.ente.com", "albums.example.org", 1)
	if _, err = newEnte("", "", custom); err == nil {
		t.Fatal("forwarded private link to cloud")
	}
	if _, err = newEnte(testAPI, "", custom); err == nil {
		t.Fatal("missing private allowlist")
	}
}
