// Build owner-signed update packages offline. Private signing keys stay off-device.
package main

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"pocket-console/internal/adminauth"
	"pocket-console/internal/maintenance"
)

func main() {
	keyFile := flag.String("key-file", "", "private publisher key file")
	generate := flag.Bool("generate-key", false, "create an owner signing key exclusively")
	binary := flag.String("binary", "", "ARM64 binary")
	component := flag.String("component", "", "console or gateway")
	version := flag.String("version", "", "embedded release version")
	out := flag.String("out", "", "output .zip")
	flag.Parse()
	if *generate {
		pub, key, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			log.Fatal(e)
		}
		f, e := os.OpenFile(*keyFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			log.Fatal("cannot create private signing key")
		}
		if _, e = f.Write(key); e != nil {
			log.Fatal(e)
		}
		f.Sync()
		f.Close()
		fmt.Println(base64.StdEncoding.EncodeToString(pub))
		return
	}
	key, e := adminauth.ReadPrivate(*keyFile)
	if e != nil || len(key) != ed25519.PrivateKeySize {
		log.Fatal("private publisher key unavailable")
	}
	b, e := os.ReadFile(*binary)
	if e != nil {
		log.Fatal(e)
	}
	sum := sha256.Sum256(b)
	m := maintenance.Release{Component: *component, Version: *version, SHA256: hex.EncodeToString(sum[:]), Size: len(b)}
	manifest, _ := json.Marshal(m)
	signature := ed25519.Sign(key, manifest)
	f, e := os.OpenFile(*out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		log.Fatal(e)
	}
	z := zip.NewWriter(f)
	for _, entry := range []struct {
		name string
		b    []byte
	}{{"manifest.json", manifest}, {"signature", signature}, {"binary", b}} {
		w, e := z.Create(entry.name)
		if e != nil {
			log.Fatal(e)
		}
		if _, e = w.Write(entry.b); e != nil {
			log.Fatal(e)
		}
	}
	if e = z.Close(); e != nil {
		log.Fatal(e)
	}
	f.Close()
	raw, e := os.ReadFile(*out)
	if e != nil {
		log.Fatal(e)
	}
	if _, _, e = maintenance.VerifyRelease(raw, ed25519.PrivateKey(key).Public().(ed25519.PublicKey)); e != nil {
		os.Remove(*out)
		log.Fatal(e)
	}
	fmt.Println("Signed", m.Component, m.Version, m.SHA256)
}
