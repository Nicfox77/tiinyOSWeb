# Early-access test guide

Start with `offline-tour.html` from the platform ZIP. Open it locally without a Pocket. Try a model profile and review a switch, then try Agent Store → ZeroClaw. Choose a guest and inspect the Docker option. Reload to reset. We want to know if the model plan and agent installation targets are clear.

## Experimental hardware test

Use an idle Pocket on firmware 0.1.62. Keep an independent owner SSH session available. Back up important data before testing changes. The read-only preview can coexist with a native console. Record any prior modifications and repeat on a stock Pocket before claiming stock compatibility.

1. Confirm the release source and the ZIP checksum. Extract the ZIP and run the setup executable from a terminal. Leave the terminal open and use the local URL it prints if a browser does not open automatically.
2. Verify USB detection or enter a local IPv4 address. For a new key, use **First time? Set up SSH** and complete the official prompts. Verify the fingerprint and login. Keep the original access working.
3. Choose **Install TiinyOS Web**. Check that compatibility runs first and a new folder has mode 0700. Complete pairing or management key entry in the terminal.
4. On an idle standalone Pocket, enable automatic startup and verify HTTPS as described below. Sign in, check CPU, RAM and NPU, then review a model profile without submitting a load or unload.
5. Under **Host services**, verify the restore setting starts disabled, enable it, reload and verify persistence, then disable it. Confirm the same models remain running. Avoid firmware and power controls.
6. Sign out, verify login again and disable automatic startup before uninstalling. For a diagnostic session alongside a native console, use **Advanced options → Read-only diagnostics** instead of enabling startup. Confirm writes are blocked and Ctrl+C closes the tunnel.
7. If an operation is uncertain, stop and record the time and last confirmed action. Do not retry a mutation, remove journals or reboot to clear a warning.

Report the platform, architecture, browser, firmware, step, expected behavior and observed result. Keep terminal output, passwords, keys, device identifiers, network details, private model names, chat data and screenshots with personal information out of public issues. See [security guidance](SECURITY.md).

## Optional boot test

Use idle hardware and verify owner SSH works independently. Close foreground sessions. Choose automatic startup and confirm the host, folder and selected networks. Check the terminal fingerprint before using HTTPS. Verify each selected route, then disable a route from another connection and check that the listener closes. Confirm QR codes open only the displayed URL. Verify Connect opens the console on port 18430 and that disconnecting does not stop the service. Confirm host controls appear only when the optional broker is installed and a compatible service exists.

If you have scheduled a reboot, enable model restoration and wait for the saved list before rebooting. After restarting, open your HTTPS bookmark with storage locked. For SSH-only use Connect after SSH returns. Submit the unlock password once. Wait for the login page. Check that the original models return, that no operation is pending and that a second connection works. If startup rolls back, choose Disable automatic startup to clear its marker before retrying. Uninstall after checking for active operations. Verify that the managed services, timer units and listeners are gone. The recovery copy remains private.

## Maintainer checks

Run `go vet ./...`, `go test -race ./...`, `python3 -B deploy/test_preview.py` and `python3 -B deploy/test_pocket_host.py` on Linux. With Chromium and Playwright or Patchright, use `python3 deploy/verify-wizard.py /path/to/linux-launcher /path/to/chrome /existing/screenshot/folder` to test the guided setup through a simulated SSH client. Use `python3 deploy/verify-setup.py /path/to/linux-launcher` to check the embedded payload, staging and SSH command arguments.

After building a bundle, exercise the ARM64 lifecycle on Linux with a user-mode emulator and an isolated network.

```sh
unshare -Urn sh -ec 'ip link set lo up; python3 -B deploy/verify-preview.py /path/to/qemu-aarch64 /path/to/bundle --chrome /path/to/chrome'
```

These fixtures substitute the Pocket hardware, operating system checks, credentials and firmware services. A successful simulation still needs confirmation on stock hardware.

## Automated checks

GitHub Actions runs **Verify source** on pushes and pull requests. The Linux checks cover Go vet, race detection, Python deployment tests, JavaScript syntax and an ARM64 build fixture. Setup unit tests run on Linux, macOS and Windows.

The installer job builds all six launchers, then exercises the Linux x64 launcher with simulated SSH. Chrome tests the offline tour and setup wizard at narrow and wide screen sizes. These checks require no Pocket, real SSH credentials or access to a private network. They do not establish compatibility with physical hardware.
