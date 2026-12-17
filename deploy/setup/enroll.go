package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The USB link is point-to-point. Do not scan other networks or send credentials
// during discovery. The host must still be verified by OpenSSH.
const usbHost = "172.16.122.81"

func usbLink(a net.Addr) bool {
	n, ok := a.(*net.IPNet)
	if !ok {
		return false
	}
	ones, bits := n.Mask.Size()
	return bits == 32 && ones == 30 && n.IP.Equal(net.ParseIP("172.16.122.82"))
}

func usbAddress() string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if usbLink(a) {
			return usbHost
		}
	}
	return ""
}

// An IP uses the vendor defaults. Leave aliases to the user's SSH configuration.
func pocketTarget(value string) string {
	host, port, explicit := strings.Cut(value, ":")
	addr := net.ParseIP(host)
	if addr != nil && addr.To4() != nil {
		if !explicit {
			port = "3588"
		}
		return "tiiny@" + host + ":" + port
	}
	if !explicit && (host == "tiiny.local" || host == "tiiny-pocket.local") {
		return "tiiny@" + host + ":3588"
	}
	return value
}

func terminal(program string, args ...string) error {
	cmd := exec.Command(program, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// Pinned from https://tiiny-cli.tiiny.cloud/manifest.json, stable v0.0.11.
// Download only after explicit enrollment confirmation. Never run an install script.
var vendorSHA = map[string]string{
	"tiiny-cli-linux-amd64-v0.0.11":       "59beb23f10e37c782ae9cb4fea4df206a8b5ced2c40a044a924c640cb9be5570",
	"tiiny-cli-linux-arm64-v0.0.11":       "5b26415558ac45bae8ed6b02f7131b934a2e38019bfc864a7cb27e8e92d6acbc",
	"tiiny-cli-darwin-amd64-v0.0.11":      "6bed6b15aedd26ba7a9f10772fd29704dcb7f7eaf7975d255662c7c608ea7d74",
	"tiiny-cli-darwin-arm64-v0.0.11":      "86ce8b4fcc8b1eee94131a5267f02e47f19736d6773dc76e925c6c15e9550615",
	"tiiny-cli-windows-amd64-v0.0.11.exe": "52e80fbf87f9868e9ed0ea2f609aa8b785b3c919457ce94a2a222594a9983235",
	"tiiny-cli-windows-arm64-v0.0.11.exe": "f77cba06cad6059e79ee045b4f077ef2caef65dd1a78468d88ed6e644d04e478",
}

func vendorCLI(dir string) (string, error) {
	if path, err := exec.LookPath("tiiny"); err == nil {
		return path, nil
	}
	name := "tiiny-cli-" + runtime.GOOS + "-" + runtime.GOARCH + "-v0.0.11"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	digest, ok := vendorSHA[name]
	if !ok {
		return "", fmt.Errorf("install the official Tiiny CLI for this platform")
	}
	fmt.Println("Downloading the official Tiiny CLI v0.0.11 for this setup session…")
	client := http.Client{Timeout: 2 * time.Minute}
	res, err := client.Get("https://tiiny-cli.tiiny.cloud/" + name)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 24<<20))
	if err != nil || res.StatusCode != http.StatusOK || fmt.Sprintf("%x", sha256.Sum256(raw)) != digest {
		return "", fmt.Errorf("Tiiny CLI download verification failed. Install the official CLI and retry")
	}
	path := filepath.Join(dir, name)
	return path, os.WriteFile(path, raw, 0700)
}

func enrollmentIP(address string) bool {
	ip := net.ParseIP(address)
	return ip != nil && ip.To4() != nil && ip.IsPrivate() && ip.String() == address
}

func enroll(address string) error {
	if !enrollmentIP(address) {
		return fmt.Errorf("use the Pocket's local IPv4 address for SSH setup")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	key := filepath.Join(home, ".ssh", "id_ed25519")
	_, priv := os.Lstat(key)
	_, pub := os.Lstat(key + ".pub")
	if os.IsNotExist(priv) && os.IsNotExist(pub) {
		if err := os.MkdirAll(filepath.Dir(key), 0700); err != nil {
			return err
		}
		fmt.Println("Creating an Ed25519 key for this computer. Choose a passphrase in the terminal.")
		if err := terminal("ssh-keygen", "-t", "ed25519", "-f", key); err != nil {
			return err
		}
	} else if priv != nil || pub != nil {
		return fmt.Errorf("incomplete default key pair. Check your SSH files or use an existing SSH alias")
	}
	dir, err := os.MkdirTemp("", "tiiny-cli-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	cli, err := vendorCLI(dir)
	if err != nil {
		return err
	}
	fmt.Println("Review the SSH agreement in the terminal. At the public key prompt use", key+".pub")
	for _, args := range [][]string{{"connect", address}, {"login"}, {"ssh", "enable"}, {"ssh", "status"}} {
		if err := terminal(cli, args...); err != nil {
			return fmt.Errorf("tiiny %s failed: %w", args[0], err)
		}
	}
	fmt.Println("Verify the device fingerprint independently before trusting this host.")
	return terminal("ssh", "-o", "StrictHostKeyChecking=ask", "-o", "ForwardAgent=no", "-o", "IdentitiesOnly=yes", "-i", key, "-p", "3588", "tiiny@"+address, "true")
}
