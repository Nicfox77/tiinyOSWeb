# tiinyOSWeb · 0.1.0-alpha.1

**TiinyOS Web is a self-hosted console that runs directly on the Tiiny AI Pocket.** Install it over SSH from Windows, macOS or Linux. Enable automatic startup and direct HTTPS, then turn off your computer. From a phone or another browser on your private network, you can unlock storage after a reboot, check device resources and manage models. No desktop TiinyOS installation is required.

[Download the installers and offline tour](https://github.com/Nicfox77/tiinyOSWeb/releases/tag/v0.1.0-alpha.1) · [Testing guide](TESTING.md) · [Security](SECURITY.md)

**Independent alpha for spare devices.** We tested installation, reboot, unlock, model restoration and removal on one modified Pocket running firmware 0.1.62. Stock devices, storage-password pairing and direct HTTPS through a full reboot still need physical verification. Pocket Labs has not endorsed this build. See [vendor notices](deploy/assets/NOTICE.md).

![Offline tour with simulated resources, models, agents, environments and host services](docs/tour.png)

The offline tour uses sample data. Some features need separately installed services on the Pocket.

## Where the console runs

| Mode | What stays running | After a reboot |
| --- | --- | --- |
| Automatic startup with direct HTTPS | The Pocket alone | Open the private HTTPS bookmark and unlock storage |
| Automatic startup with SSH only | The Pocket, plus a tunnel while browsing | Reconnect through setup and unlock storage |
| Foreground preview | The Pocket process and an open SSH session | Unlock storage independently and start another session |

```mermaid
flowchart LR
  Browser -->|Private HTTPS| Gateway
  subgraph Pocket
    Gateway -->|Before unlock| Unlock[Storage unlock]
    Gateway -->|After unlock| Console[Web console]
    Console --> API[Pocket services]
    Console --> Broker[Optional host integrations]
  end
```

## Start here

**Just exploring?** Download the offline tour, open it in a browser and try six simulated features. It requires no login, device or network connection.

**Testing a spare Pocket?** Choose the ZIP matching your computer. Extract the entire ZIP. Start the executable from a terminal so SSH and password prompts remain visible.

| Computer | Setup command after extraction |
| --- | --- |
| Windows x64, PowerShell | `.\tiinyOSWeb-setup-windows-amd64.exe` |
| Windows ARM, PowerShell | `.\tiinyOSWeb-setup-windows-arm64.exe` |
| macOS on Apple silicon | `./tiinyOSWeb-setup-darwin-arm64` |
| Intel Mac | `./tiinyOSWeb-setup-darwin-amd64` |
| Linux x64 | `./tiinyOSWeb-setup-linux-amd64` |
| Linux ARM64 | `./tiinyOSWeb-setup-linux-arm64` |

The launcher opens a local setup page with a random address. Keep that address private. **Find local names** checks whether two common names resolve locally. A match is a suggestion only. You can instead enter a trusted SSH alias or owner login and device address directly. Follow **Check compatibility → Install or update the preview → Open read-only session**. All password prompts stay in the terminal. See [the testing checklist](TESTING.md) before installation.

## Requirements

Choose the build for **your computer**, with `amd64` for Intel or AMD and `arm64` for Apple silicon or ARM PCs. macOS builds are labeled `darwin`. These builds are unsigned. Native Windows and macOS runs are still unverified. If your platform blocks an unsigned executable, use the offline tour. Verify their origin and checksum independently. Each file includes the ARM64 Pocket console and TiinyOS browser interface. You only need OpenSSH on the computer. No desktop TiinyOS installation, Go toolchain or vendor download is required.

Use a spare, unlocked ARM64 Pocket on idle firmware 0.1.62 with Python 3.10+, a storage password or management API key, and a trusted non-root SSH login. Check the host fingerprint independently before connecting. Allow 1152 MiB free. Install can create a new private folder directly under /data. Existing directories must belong to the SSH user and have mode 0700. Use a dedicated directory with simple names and no spaces. The launcher creates a console subdirectory there. The read-only session can run alongside a native console on port 8431. No Tailscale or model reload service is required. Read [the testing checklist](TESTING.md) first.

## Keep the console running on the Pocket

1. Start setup while storage is unlocked. Choose **Check compatibility**, then **Install or update the preview**. At the management key prompt, enter the key or type `pair` to authenticate once with your storage password through the native loopback API. Setup validates the returned key before saving it to encrypted storage. Choose a separate console password.
2. Choose **Start automatically after reboot** for the console and unlock gateway, or **Start automatically with host integrations** to also allow the console to manage supported host services. Confirm the device and enter your sudo password in the terminal. These options enable management access. Do not run a second controller.
3. Choose **Local network and USB**, **Local network, USB and Tailscale**, **Tailscale only** or **SSH only**. The wizard defaults to local network and USB. Use an enrolled Tailscale or Headscale device for mesh access.
4. Bookmark the HTTPS address printed in your setup terminal. Verify the certificate as described below before entering any password. You can close setup and turn off the computer. After the Pocket reboots, open the bookmark, unlock storage once and sign in when the console starts.
5. To update, roll back or switch host integrations, wait for operations to settle and choose **Disable automatic startup** first. This removes the generated certificate and network settings. Install the update, enable startup with the matching launcher, and check the new fingerprint. Uninstall also removes the managed model timer. Keep the recovery directory private.

### Console access

Open **Pocket settings → Console access** to choose Wi-Fi or Ethernet, USB and Tailscale independently. Scan a QR code to open the same address on another device. To switch routes, enable the new route first and confirm that it works from a second browser. The current connection is protected. For SSH only, use **Connect over SSH or recover access** in setup and clear all three options from that session.

The gateway listens on HTTPS port 18443 on selected private IPv4 interfaces, even before storage unlock. Local and USB connections require the same subnet. The mesh listener accepts Tailscale IPv4 clients on tailscale0 or owner-mesh0. Existing tailnet access rules still apply. Address changes are picked up automatically. Prefer a DHCP reservation or the device hostname ending in .local on networks with working mDNS. The gateway does not publish DNS records or enroll the device. Do not forward console ports on a router.

**Check the certificate before signing in.** A device-generated certificate is self-signed. Compare its SHA-256 fingerprint in the browser with the trusted SSH setup terminal. A QR code carries only the address. If fingerprints differ, stop and verify through SSH. A new address, renewal or reinstallation can change the fingerprint. For a fresh reading, run this on the Pocket over an independently verified SSH session, even when storage is locked.

```sh
curl --unix-socket /run/tiinyos-web-access/control.sock http://localhost/
```

If direct access is unavailable, choose **Connect over SSH or recover access** and visit http://127.0.0.1:18430. Keep the tunnel open while using this route. It works with storage locked. Keep a working owner login.

The optional privileged broker checks the calling user on a private Unix socket. It connects to available Docker services, a compatible Pocket Incus workspace runtime and Tailscale. Third-party runtimes, containers and network enrollment remain separate.

The terminal equivalents are `enable`, `integrate`, `connect` and `disable`. Append `local`, `all`, `mesh` or `ssh` after the directory for enable or integrate. Omitting the mode in terminal commands retains SSH-only access.

```sh
./tiinyOSWeb-setup-linux-amd64 enable owner@pocket:3588 /data/tiinyos-web local
```

See [security guidance](SECURITY.md) for using an existing trusted certificate.

## Optional terminal commands

Use your trusted SSH alias or substitute the owner, host and SSH port below. Omit the port to use your SSH configuration. On macOS or Linux, make the verified file executable first. On Windows PowerShell use `.\tiinyOSWeb-setup-windows-amd64.exe` in place of the Linux filename.

```sh
./tiinyOSWeb-setup-linux-amd64 verify
./tiinyOSWeb-setup-linux-amd64 check owner@pocket:3588 /data/tiinyos-web
./tiinyOSWeb-setup-linux-amd64 install owner@pocket:3588 /data/tiinyos-web
./tiinyOSWeb-setup-linux-amd64 run owner@pocket:3588 /data/tiinyos-web
```

Install first checks the host, transfers the payload over a separate connection and opens another SSH session for checks, the management key and a new console password. Enter secrets only when prompted. The verify command checks embedded integrity only. Run starts a foreground read-only session and forwards http://127.0.0.1:18431 automatically. Keep the terminal open. Stop with Ctrl+C. Use the same arguments with `rollback` or `uninstall` after stopping. In the wizard select **Uninstall and keep recovery files** and confirm the destination. The terminal shows the retired folder under your chosen directory’s console subfolder. It retains the API key, releases and journals. Reinstalling there starts a fresh read-only preview with new prompts. Management stays blocked while retired records are present. Foreground sessions end when you disconnect.

## Management and automatic model restore

Choose **Open management session** in setup or replace `run` with `manage`. This permits real device changes after sign-in. Owner sudo checks for existing controllers and provisions the systemd timer `tiinyos-web-residency.timer`. Only use one management installation. Leave any existing native controller in place and use read-only mode if setup reports a conflict. Stop other clients before making changes.

In **Pocket settings → Host services → Model residency**, choose **Enable automatic restore**. This is off by default. The timer runs the owner worker when enabled, even after the SSH session ends. It records the idle loaded models on unlocked storage. After reboot and unlock it starts missing models one at a time. Disabling leaves loaded models alone. A pending restore needs inspection before another attempt. Re-enabling starts a fresh inventory. Uninstall needs sudo to remove the managed timer and service. Stop active operations first.

## Explore six features offline

Run `python3 deploy/walkthrough.py /tmp/pocket-tour.html` and open that local file in a browser. The walkthrough uses the project’s management controls with simulated readings, in-memory profiles and no device connection. It contains no extracted TiinyOS assets. Try Models → Profiles → Coding, then Environments → Container development. Reload to reset the walkthrough.

## Try the core UI without a Pocket

Use Go 1.27.5 or a later patched release and a Linux machine. No device credential is needed.

```sh
sha256sum -c SHA256SUMS
go test ./...
go run ./cmd/pocket-console -mode demo -addr 127.0.0.1:18431
```

Open http://127.0.0.1:18431 on that machine. The demo uses sample data and the core dashboard. The TiinyOS desktop UI needs an authenticated session and the bundled renderer. Stop with Ctrl+C.

## What the preview includes

| Component | Availability |
| --- | --- |
| Authenticated console, device readings and model status | Core, after storage unlock |
| TiinyOS layout, setup guide, resource history and browser model plans | Bundled edition |
| Device settings | Explicit management session, subject to device support and confirmation |
| Model changes | Management sessions use a private coordinator shared with the restore worker |
| Host integrations | Optional broker for supported existing services. App backends and guest runtimes require separate provisioning |
| Desktop Node services, inference, chat, external shared model coordinator and signed maintenance | Separate deployment required. Source adapters are included for review where available |

Foreground sessions use loopback behind owner SSH. Persistent mode adds optional direct HTTPS. Existing native installations require a separate migration. The full development setup has additional dependencies. Do not run privileged host scripts from this snapshot as an installation shortcut.

## Build from source

On a Linux controller with Bash, Python 3.10+ and a patched Go toolchain, work outside a public checkout for all outputs. Check the source origin independently. The manifest detects changed files and has no publisher signature.

```sh
umask 077
out=$(mktemp -d)
deploy/build.sh --version 0.1.0-alpha.1 --out "$out/build"
python3 -I deploy/preview.py package "$out/build/pocket-console-linux-arm64" "$out/bundle"
```

The default package verifies and includes the bundled renderer. To produce all six standalone launchers from the bundled edition, run `python3 -IB deploy/build-setup.py "$out/build/pocket-console-linux-arm64" "$out/setup"`. The source-only edition requires `--core-only` on the package command or `--app /path/to/TiinyOS.app/Contents/Resources/app` for an authorized matching extraction. The manual steps below apply to the Python package.

Save the printed SHA-256 bundle digest independently. Transfer only the bundle and the reviewed `deploy/preview.py` to an owner-controlled location on unlocked encrypted storage over pinned SSH. Keep the bundle outside the installation directory. Compare the script's digest to the controller copy. A digest received alongside an untrusted download cannot establish its origin.

## Run on a test device

Read [TESTING.md](TESTING.md) and [SECURITY.md](SECURITY.md) first. Use a spare ARM64 Pocket with idle firmware 0.1.62, storage already unlocked and independent owner access. The hardware installation path still needs stock-device qualification. An unverifiable version, pending updater work or an occupied preview port blocks installation. Manual management also refuses existing consoles, shared model control or unverified controller paths. Do not bypass checks. Keep firmware and power controls untouched.

Use an unprivileged owner terminal with a management API key or local pairing. If the owner has no supported way to pair or obtain a key or a private directory on /data, stop. Do not paste credentials into commands. On the Pocket set `work` to a new owner-writable path such as /data/tiinyos-web/console ending in /console beneath an existing private owner directory and `digest` to the digest recorded on the controller. Run from the directory containing preview.py and bundle.

```sh
mkdir -m 700 "$work"
python3 -I preview.py preflight "$work" bundle "$digest"
python3 -I preview.py install "$work" bundle "$digest"
python3 -I preview.py run "$work"
```

Preflight copies into temporary storage and executes the verified binary to check the local management API, model access, dashboard and firmware. It sends no device changes and retains no credentials. Install repeats those checks, asks for a separate console password of at least 16 characters and stores a password hash and management key in private files. Start read-only. Login and logout work. Observation mode uses passive system readings. Dedicated NPU polling stays off because it can advance a pending model load on some firmware. Other POST requests, including library writes, are blocked. On your computer use an SSH tunnel with a trusted host alias.

```sh
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:18431:127.0.0.1:18431 OWNER_POCKET_ALIAS
```

Visit http://127.0.0.1:18431 in a dedicated browser profile. Open the setup guide from the preview button or Settings → Workspace. Some unavailable services leave controls visible. Use Ctrl+C to stop. Only a qualified owner who intends to allow device changes should start a new session with `run "$work" --manage`. The flag applies to that process only. Never expose the listener publicly.

## Upgrade and rollback

Stop the foreground process and confirm all operations are settled. Use a new bundle and digest with the same preflight and install commands. Selection is atomic. Credentials and state remain shared across versions. To select the previous verified binary and its renderer, stop the process, run `python3 -I preview.py rollback "$work"`, then run again. This does not undo firmware, model or data changes. Check schema compatibility before changing versions.

To retire the preview, stop it and run `python3 -I preview.py uninstall "$work"`. This renames the installation to a private retired directory, preserving credentials, versions and journals. Nothing runs at boot. The original bundle and any retired directories still contain sensitive material. Keep them protected and do not include them in support requests.

## License

Original tiinyOSWeb code is licensed under [Apache 2.0](LICENSE).
The [project notice](NOTICE) lists exclusions and third-party terms.
Pocket Labs retains its rights in the proprietary TiinyOS interface.
The bundled ZIP is separate from the code covered by Apache 2.0.
