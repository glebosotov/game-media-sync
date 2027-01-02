package main

import (
	"crypto/md5" // S3 Content-MD5 is a transport checksum.
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/openziti/secretstream"
	"golang.org/x/crypto/blake2b"
)

const (
	enteChunk = 4 << 20
	entePart  = 16 << 20
)

func checkEnteSize(n int64) error {
	if n <= 0 || n > 10<<30 || n+((n+enteChunk-1)/enteChunk)*secretstream.StreamABytes > 10<<30 {
		return errors.New("expected a nonempty file up to 10 GiB including Ente encryption overhead")
	}
	return nil
}

func contentHash(src io.Reader) (string, error) {
	digest, _ := blake2b.New512(nil)
	if _, err := io.Copy(digest, src); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(digest.Sum(nil)), nil
}

func fileHashes(f *os.File, original string) (enteHashes, error) {
	var h enteHashes
	var err error
	h.Hash, err = contentHash(f)
	if err != nil {
		return h, err
	}
	if _, err := f.Seek(0, 0); err != nil {
		return h, err
	}

	// Steam clips are directories of segments. Use the assembled content hash.
	if info, err := os.Stat(original); err != nil {
		return h, err
	} else if info.IsDir() {
		return h, nil
	}
	src, err := os.Open(original)
	if err != nil {
		return h, err
	}
	defer src.Close()
	raw := sha256.New()
	if _, err = io.Copy(raw, src); err != nil {
		return h, err
	}
	h.Source = fmt.Sprintf("%x", raw.Sum(nil))
	return h, nil
}

type enteBlob struct {
	Data   []byte `json:"encryptedData"`
	Header []byte `json:"decryptionHeader"`
}

func encryptJSON(key []byte, v any) (enteBlob, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return enteBlob{}, err
	}
	stream, header, err := secretstream.NewEncryptor(key)
	if err != nil {
		return enteBlob{}, err
	}
	encrypted, err := stream.Push(data, secretstream.TagFinal)
	return enteBlob{encrypted, header}, err
}

func (b enteBlob) decode(key []byte, v any) error {
	if len(key) != secretstream.StreamKeyBytes || len(b.Header) != secretstream.StreamHeaderBytes {
		return errEnteData
	}
	stream, err := secretstream.NewDecryptor(key, b.Header)
	if err != nil {
		return errEnteData
	}
	data, tag, err := stream.Pull(b.Data)
	if err != nil || tag != secretstream.TagFinal || json.Unmarshal(data, v) != nil {
		return errEnteData
	}
	return nil
}

type enteObject struct {
	Key    string `json:"objectKey"`
	Header []byte `json:"decryptionHeader"`
	Size   int64  `json:"size"`
}

func encryptStream(dst io.Writer, src io.Reader, n int64, key []byte) ([]byte, error) {
	if err := checkEnteSize(n); err != nil {
		return nil, err
	}
	stream, header, err := secretstream.NewEncryptor(key)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, min(n, enteChunk))
	for n > 0 {
		block := buf[:min(n, enteChunk)]
		if _, err = io.ReadFull(src, block); err != nil {
			return nil, err
		}
		n -= int64(len(block))
		tag := byte(secretstream.TagMessage)
		if n == 0 {
			tag = secretstream.TagFinal
		}
		ciphertext, err := stream.Push(block, tag)
		if err != nil {
			return nil, err
		}
		if _, err = dst.Write(ciphertext); err != nil {
			return nil, err
		}
	}
	return header, nil
}

func (c *ente) storageRequest(target string, body []byte, checksum string) ([]byte, http.Header, error) {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.User != nil || !c.storage[strings.ToLower(u.Host)] || u.Fragment != "" || u.RawQuery == "" {
		return nil, nil, errors.New("unexpected Ente storage URL, check ENTE_STORAGE_ORIGINS")
	}
	if checksum != "" {
		return c.request("PUT", target, body, http.Header{"Content-MD5": {checksum}})
	}
	return c.request("POST", target, body, http.Header{"Content-Type": {"text/xml"}})
}

type completedPart struct {
	PartNumber int
	ETag       string
}
type completion struct {
	XMLName xml.Name        `xml:"CompleteMultipartUpload"`
	Parts   []completedPart `xml:"Part"`
}

// Museum signs checksums before it returns upload URLs. Spool ciphertext
// once so even a multi-gigabyte capture needs only one part in memory.
func (c *ente) putEncrypted(src io.Reader, n int64, key []byte) (obj enteObject, err error) {
	f, err := os.CreateTemp("", ".gmedia-encrypted-*")
	if err != nil {
		return obj, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	obj.Header, err = encryptStream(f, src, n, key)
	if err != nil {
		return obj, err
	}
	obj.Size, err = f.Seek(0, io.SeekCurrent)
	if err != nil {
		return obj, err
	}
	buf := make([]byte, min(obj.Size, entePart))
	read := func(i int) ([]byte, error) {
		offset := int64(i) * entePart
		part := buf[:min(obj.Size-offset, entePart)]
		_, err := f.ReadAt(part, offset)
		return part, err
	}
	var checks []string
	for i := 0; int64(i)*entePart < obj.Size; i++ {
		part, err := read(i)
		if err != nil {
			return obj, err
		}
		sum := md5.Sum(part)
		checks = append(checks, base64.StdEncoding.EncodeToString(sum[:]))
	}
	var signed struct {
		ObjectKey, URL, CompleteURL string
		PartURLs                    []string
	}
	if len(checks) == 1 {
		err = c.museum("upload-url", map[string]any{"contentLength": obj.Size, "contentMD5": checks[0]}, &signed)
		signed.PartURLs = []string{signed.URL}
	} else {
		err = c.museum("multipart-upload-url", map[string]any{"contentLength": obj.Size, "partLength": entePart, "partMd5s": checks}, &signed)
	}
	if err != nil {
		return obj, err
	}
	if signed.ObjectKey == "" || len(signed.PartURLs) != len(checks) {
		return obj, errEnteData
	}
	obj.Key = signed.ObjectKey
	var done completion
	for i, target := range signed.PartURLs {
		part, err := read(i)
		if err != nil {
			return obj, err
		}
		_, headers, err := c.storageRequest(target, part, checks[i])
		if err != nil {
			return obj, err
		}
		if len(checks) > 1 {
			tag := headers.Get("ETag")
			if tag == "" {
				return obj, errEnteData
			}
			done.Parts = append(done.Parts, completedPart{i + 1, tag})
		}
	}
	if len(checks) > 1 {
		body, err := xml.Marshal(done)
		if err != nil {
			return obj, err
		}
		response, _, err := c.storageRequest(signed.CompleteURL, body, "")
		if err != nil {
			return obj, err
		}
		var result struct {
			XMLName xml.Name `xml:"CompleteMultipartUploadResult"`
		}
		if xml.Unmarshal(response, &result) != nil {
			return obj, errEnteData
		}
	}
	return obj, nil
}
