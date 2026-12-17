// Setup carries a verified Pocket preview and uses the owner's OpenSSH client.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// The build adds an embedded payload and its two digests in a temporary directory.
var payload []byte
var checksum, bundleID, helper string

//go:embed stage.py
var stage []byte

var target = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
var folder = regexp.MustCompile(`^/data(/[a-zA-Z0-9_][a-zA-Z0-9._-]*)+$`)

func destination(value string) (string, string, error) {
	host, port, explicit := strings.Cut(pocketTarget(value), ":")
	if !target.MatchString(host) {
		return "", "", fmt.Errorf("use a trusted SSH alias or user@host")
	}
	if explicit {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != port {
			return "", "", fmt.Errorf("use an SSH port between 1 and 65535")
		}
	}
	return host, port, nil
}

func connect(action, host, path, token string, upload bool) error {
	args := []string{"-o", "StrictHostKeyChecking=yes", "-o", "ForwardAgent=no", "-o", "ExitOnForwardFailure=yes"}
	if action == "connect" {
		args = append(args, "-N", "-T", "-L", "127.0.0.1:18430:127.0.0.1:18430")
	} else if upload {
		args = append(args, "-T")
		action = "receive"
	} else {
		args = append(args, "-t")
		if action == "run" || action == "manage" {
			args = append(args, "-L", "127.0.0.1:18431:127.0.0.1:18431")
		}
	}
	host, port, err := destination(host)
	if err != nil {
		return err
	}
	if port != "" {
		args = append(args, "-p", port)
	}
	code := base64.StdEncoding.EncodeToString(stage)
	command := fmt.Sprintf("python3 -I -c 'import base64;exec(base64.b64decode(\"%s\"))' %s %s %s %s %s", code, action, path, token, checksum, bundleID)
	args = append(args, host)
	if action != "connect" {
		args = append(args, command)
	} else {
		fmt.Println("Open http://127.0.0.1:18430 after SSH connects. Ctrl+C closes only this tunnel.")
	}
	cmd := exec.Command("ssh", args...)
	cmd.Stdin = os.Stdin
	if upload {
		cmd.Stdin = bytes.NewReader(payload)
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 255 {
		return fmt.Errorf("SSH failed. Check the owner login, trusted host key, address and local forwarding port")
	}
	return err
}

func accessMode(mode string) bool {
	switch mode {
	case "local", "mesh", "all", "ssh", "lan", "usb", "lan-mesh", "usb-mesh":
		return true
	}
	return false
}

func run(args []string) error {
	if len(payload) == 0 || fmt.Sprintf("%x", sha256.Sum256(payload)) != checksum {
		return fmt.Errorf("missing or damaged setup payload")
	}
	if len(args) == 1 && args[0] == "verify" {
		fmt.Println("Verified embedded console", bundleID)
		return nil
	}
	if len(args) == 4 && (args[0] == "enable" || args[0] == "integrate") && accessMode(args[3]) && folder.MatchString(args[2]) {
		return connect(args[0]+"-"+args[3], args[1], args[2], helper, false)
	}
	if len(args) != 3 || !folder.MatchString(args[2]) {
		return fmt.Errorf("expected a trusted SSH alias or user@host and a private directory under /data")
	}
	switch args[0] {
	case "enroll":
		return enroll(args[1])
	case "check", "run", "manage", "enable", "integrate", "connect", "disable", "rollback", "uninstall":
		return connect(args[0], args[1], args[2], helper, false)
	case "install":
		fmt.Println("Checking storage and the console port on", args[1])
		if err := connect("check", args[1], args[2], helper, false); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown action")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	token := fmt.Sprintf("%x", nonce)
	fmt.Println("Transferring TiinyOS Web over SSH to", args[1])
	if err := connect(args[0], args[1], args[2], token, true); err != nil {
		return err
	}
	return connect(args[0], args[1], args[2], token, false)
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 || (len(args) == 1 && args[0] == "wizard") {
		if err := wizard(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if args[0] == "--help" || args[0] == "-h" {
		fmt.Println("TiinyOS Web · standalone console · requires a trusted SSH host. Connect works before storage unlock")
		fmt.Println("Use a Pocket IP address for the default tiiny login on port 3588, or a trusted SSH alias.")
		fmt.Println("Usage: setup wizard | setup verify | setup check|install|run|manage|enable|integrate|connect|disable|rollback|uninstall IP_OR_SSH_TARGET /data/OWNER_DIRECTORY")
		fmt.Println("Append local, all, mesh or ssh to enable or integrate. Without a mode the CLI uses SSH only.")
		fmt.Println("Install creates /data/tiinyos-web when selected. Existing directories must be owner-only (0700). Run is read-only. Manage enables writes and installs a gated restore timer using sudo. Both use localhost:18431.")
		return
	}
	if err := run(args); err != nil {
		fmt.Fprintln(os.Stderr, "Setup stopped:", err)
		os.Exit(1)
	}
}
