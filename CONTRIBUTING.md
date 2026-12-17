# Contributing to TiinyOS Web

You can work on the console, setup wizard and documentation without owning a Pocket. For bugs and feature ideas, [open an issue](https://github.com/Nicfox77/tiinyOSWeb/issues/new/choose). For a vulnerability or exposed credential, [report it privately](https://github.com/Nicfox77/tiinyOSWeb/security/advisories/new) and follow [SECURITY.md](SECURITY.md).

## Start a change

1. Fork the repository, clone your fork and create a branch from the latest `main`.
2. Keep the change focused. Include a regression test when fixing a bug.
3. Use synthetic data for fixtures. Check screenshots and logs for account names, SSH details, credentials, device IDs and private addresses before sharing them.

The Go server lives in `cmd/` and `internal/`. Browser integrations live in `web/static/js/` and the setup wizard lives in `deploy/setup/`. The [TiinyOS interface archive](deploy/assets/NOTICE.md) contains proprietary files. Keep changes to the browser integration separate from the archive. Please leave desktop installers, model weights, private configuration and device backups out of your PR. See [LICENSE](LICENSE) and [NOTICE](NOTICE) for the terms covering original project code and third-party material.

## Test your change

Run the checks relevant to your work from the repository root. CI uses Go 1.27.5. The full Linux checks also use Python 3, Node.js, Bash and a C compiler for the Go race detector.

```sh
go test ./deploy/setup
go vet ./...
go test -race ./...
python3 -B deploy/test_preview.py
python3 -B deploy/test_pocket_host.py
deploy/build_test.sh
node --check web/static/js/desktop-manage.js
node --check web/static/js/desktop-services.js
```

CI also builds the launchers and exercises the browser flows with simulated SSH. If you test on hardware, follow [TESTING.md](TESTING.md) and include the host OS, Pocket firmware and whether the device was modified. Describe any changes to services, credentials, networking or stored data and how to undo them.

## Submit a pull request

Stage only the files you intend to contribute. From a clean working tree with your changes staged, regenerate the checksum manifest on Linux, including new tracked files and excluding the manifest itself.

```sh
git ls-files -z -- ':!SHA256SUMS' | LC_ALL=C sort -z | xargs -0 sha256sum > SHA256SUMS
sha256sum --quiet -c SHA256SUMS
git add SHA256SUMS
git diff --cached --check
git diff --cached --stat
```

Commit, push your branch and open a pull request against `main`. Explain how to reproduce the issue or try the feature. Include redacted screenshots for visible changes. List the checks you ran and any gaps.

The five required checks cover the Linux test suite, packaged installer and setup tests on Linux, macOS and Windows. If `main` advances, update your branch and refresh the manifest before merging. GitHub may ask a maintainer to approve the first workflow run from a fork.
