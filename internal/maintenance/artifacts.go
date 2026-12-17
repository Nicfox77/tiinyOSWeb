// Package maintenance implements the independent owner maintenance surface.
package maintenance

import (
	"archive/zip"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
)

const MaxArtifact = 64 << 20

var safeID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,95}$`)

type Release struct {
	Component string `json:"component"`
	Version   string `json:"version"`
	SHA256    string `json:"sha256"`
	Size      int    `json:"size"`
}

// VerifyRelease authenticates the exact manifest bytes before trusting fields.
// Only one static ARM64 executable and two small metadata entries are accepted.
func VerifyRelease(raw []byte, public ed25519.PublicKey) (Release, []byte, error) {
	var out Release
	fail := func() (Release, []byte, error) { return out, nil, errors.New("Invalid or untrusted release package") }
	if len(raw) > MaxArtifact || len(public) != ed25519.PublicKeySize {
		return fail()
	}
	z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil || len(z.File) != 3 {
		return fail()
	}
	entries := map[string][]byte{}
	for _, f := range z.File {
		limit := int64(MaxArtifact)
		if f.Name != "binary" {
			limit = 4096
		}
		if f.Name != "binary" && f.Name != "manifest.json" && f.Name != "signature" {
			return fail()
		}
		if _, ok := entries[f.Name]; ok || !f.Mode().IsRegular() || f.UncompressedSize64 > uint64(limit) {
			return fail()
		}
		r, e := f.Open()
		if e != nil {
			return fail()
		}
		b, e := io.ReadAll(io.LimitReader(r, limit+1))
		r.Close()
		if e != nil || int64(len(b)) > limit {
			return fail()
		}
		entries[f.Name] = b
	}
	if !ed25519.Verify(public, entries["manifest.json"], entries["signature"]) || json.Unmarshal(entries["manifest.json"], &out) != nil {
		return fail()
	}
	b := entries["binary"]
	sum := sha256.Sum256(b)
	if (out.Component != "console" && out.Component != "gateway") || !safeID.MatchString(out.Version) || out.SHA256 != hex.EncodeToString(sum[:]) || out.Size != len(b) || len(b) < 64 || !bytes.Equal(b[:6], []byte{127, 'E', 'L', 'F', 2, 1}) || b[18] != 183 || b[19] != 0 {
		return fail()
	}
	return out, b, nil
}

// Backups use an authenticated envelope. Passwords and derived keys never persist.
func SealBackup(raw []byte, password string) ([]byte, error) {
	if len(password) < 16 || len(password) > 1024 || len(raw) > MaxArtifact {
		return nil, errors.New("Use a backup passphrase of 16–1024 bytes; backups are limited to 64 MiB")
	}
	salt := make([]byte, 32)
	if _, e := rand.Read(salt); e != nil {
		return nil, e
	}
	key, e := pbkdf2.Key(sha256.New, password, salt, 600000, 32)
	if e != nil {
		return nil, e
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	a, e := cipher.NewGCM(block)
	if e != nil {
		return nil, e
	}
	nonce := make([]byte, a.NonceSize())
	if _, e = rand.Read(nonce); e != nil {
		return nil, e
	}
	header := append([]byte("PCBACKUP1"), salt...)
	header = append(header, nonce...)
	return a.Seal(header, nonce, raw, header), nil
}
func OpenBackup(raw []byte, password string) ([]byte, error) {
	if len(raw) < 68 || len(raw) > MaxArtifact+128 || string(raw[:9]) != "PCBACKUP1" || len(password) < 16 || len(password) > 1024 {
		return nil, errors.New("Invalid encrypted backup or passphrase")
	}
	key, e := pbkdf2.Key(sha256.New, password, raw[9:41], 600000, 32)
	if e != nil {
		return nil, e
	}
	block, _ := aes.NewCipher(key)
	a, _ := cipher.NewGCM(block)
	plain, e := a.Open(nil, raw[41:53], raw[53:], raw[:53])
	if e != nil {
		return nil, errors.New("Invalid encrypted backup or passphrase")
	}
	return plain, nil
}
