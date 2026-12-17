# Security and distribution

Treat a console administrator as a device owner. An enabled browser terminal grants root in the selected guest. Nested Docker guests share the host kernel. Resource ceilings apply per guest and do not reserve RAM. Keep host mounts and the Docker socket out of guests.

The preview has one administrator. Each SSH tunnel must use a trusted host. Use a dedicated browser profile and no untrusted local services. Cookies are scoped to a hostname and can reach other ports on the same host. Never place development listeners on a public address.

Persistent mode installs the gateway under /var/lib/tiinyos-web and systemd units under /etc/systemd/system. It does not store the storage password. Console credentials, the device management key and model state stay under the chosen encrypted directory. The optional root broker allows the SSH owner and processes running as that user to invoke its restricted management operations. Only enable it on a trusted single-owner system. Disabling startup leaves the independent restore timer configured. Uninstall removes that timer and retains a recovery copy containing the management key.

## Direct HTTPS

Keep the device on trusted networks. The gateway stores its generated TLS private key and selected networks in the private systemd state directory tiinyos-web-access outside encrypted storage so the unlock page can work after a reboot. A local privileged user can access the key. Keep the device physically secure. The control socket accepts the configured SSH owner and root only. Network settings require an authenticated management session with confirmation. Disabling automatic startup removes this state.

For a trusted DNS name, provision a combined PEM with its full chain and matching private key in a root-only file outside /data. An existing Tailscale certificate for the device's full DNS name also works. Use a systemd drop-in for tiinyos-web-gateway.service with the following contents.

```ini
[Service]
LoadCredential=https.pem:/etc/tiinyos-web/https.pem
```

Reload systemd and restart the gateway from an independent SSH session. Use a DNS name explicitly listed in the certificate, resolving to a permitted interface, on port 18443. IP-based bookmarks keep the generated certificate. Manage DNS and certificate renewal separately. Restart the gateway after renewal. Keep SSH recovery available when changing certificates. A broken credential can prevent the service starting. Remove your drop-in to revert to the device certificate. Uninstall leaves owner-supplied certificates and drop-ins untouched.

Site settings for an existing full deployment belong in private/site.json beside admin.json. See deploy/site.example.json for the schema. Use a DNS name covered by the certificate, the actual mesh address and its canonical network within 100.64.0.0/10. For an existing USB uploader gate, set usb_address to the Pocket address on its private USB /30 and verify that the uploader binds to that address. Omitting this field disables the gate. Omit both guest fields unless using the guest bridge. Keep that bridge separate from 10.230.78.0/29 and 10.230.79.0/29. Only configure memory_model after verifying the local Hindsight service, private routing and inference provider. Hindsight agents share one bank. Revoke each key separately. Changing memory providers does not revoke access or migrate documents.

The source snapshot excludes owner history, releases, private state, extracted TiinyOS, model weights and signing keys. The bundled edition adds a pinned proprietary interface archive. See [the asset notice](deploy/assets/NOTICE.md). Keep personal builds, SSH details and device data private. Bundled htmx 2.0.4 uses the zero-clause BSD license. See web/static/js/HTMX-LICENSE.txt, web/static/js/noble-hashes/LICENSE and web/static/xterm/LICENSE and FIT-LICENSE for included notices. See LICENSE and NOTICE for the Apache 2.0 terms and exclusions. Review vendor and third-party terms separately before redistribution.

Use [GitHub’s private vulnerability reporting form](https://github.com/Nicfox77/tiinyOSWeb/security/advisories/new) to contact the maintainer. Start with the affected version and impact. Do not post private diagnostics to Discord.
