# Early-access test guide

Start with `offline-tour.html` from the platform ZIP. Open it locally without a Pocket. Try a model profile and review a switch, then try Agent Store → ZeroClaw. Choose a guest and inspect the Docker option. Reload to reset. We want to know if the model plan and agent installation targets are clear.

## Experimental hardware test

Use a spare, idle Pocket on firmware 0.1.62. Keep an independent owner SSH session available. Avoid using the preview on a primary device. The read-only preview can coexist with a native console. Record any prior modifications and repeat on a stock Pocket before claiming stock compatibility.

1. Confirm the release source and the ZIP checksum. Extract the ZIP and run the setup executable from a terminal. Leave the terminal open and use the local URL it prints if a browser does not open automatically.
2. Choose **Check compatibility**. Enter an already trusted SSH destination and the default /data/tiinyos-web folder. Confirm that Check leaves a missing folder absent and Install creates it with mode 0700. This step checks basic host requirements only. If the check fails, read the terminal error and stop. Do not bypass compatibility or SSH checks.
3. Choose **Install or update the preview**. Follow the terminal prompts. The installer verifies the management API and firmware before selecting a build. Do not share the key or password. No system service is installed.
4. Select **Open read-only session**, then **Start session**. Wait for the terminal to confirm the read-only session. Open the console in a dedicated browser profile and sign in. Check the dashboard, resource history and model list. Record any unavailable readings. Check that the preview blocks changes. Sign out and confirm the login prompt returns.
5. On an idle standalone device only, stop the read-only session and choose **Open management session**. Verify the destination, approve sudo and sign in. In Pocket settings → Host services enable model restore, check the saved list after an idle interval, then disable it. Confirm the same models remain running. Do not use firmware or power controls for this test.
6. Stop with Ctrl+C. Verify the local port closes. Restart the launcher, open the installed preview and confirm that login still works. Stop it again. Use the documented uninstall action and verify the process is gone. Retirement preserves local files and credentials under the owner directory.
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
