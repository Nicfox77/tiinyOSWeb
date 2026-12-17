#!/usr/bin/env bash
#
# Build the Pocket Console binary for the Tiiny Pocket (linux/arm64).
#
# LOCAL ONLY. This script never contacts the device, never uploads anything,
# never installs anything and never reads a credential file. It compiles a
# single static binary into the repository's ignored dist/ directory.
#
# The binary is the only artifact this project puts on the device. It is
# delivered as a versioned release and verified by SHA-256 on the device
# side; see docs/deployment.md for the delivery, rollback and security plan.
#
# Usage:
#   deploy/build.sh [--version VERSION] [--out DIR] [--no-strip] [--help]
#
# Environment:
#   GOFLAGS_EXTRA   extra flags passed to "go build" (word-split on purpose)
#
set -euo pipefail

readonly PROGRAM='build.sh'
readonly TARGET_OS='linux'
readonly TARGET_ARCH='arm64'
readonly PACKAGE='./cmd/pocket-console'
readonly BINARY_NAME='pocket-console-linux-arm64'

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd -- "${SCRIPT_DIR}/.." && pwd)"

OUT_DIR="${REPO_ROOT}/dist"
VERSION=''
STRIP=1

usage() {
	cat <<EOF
Usage: ${PROGRAM} [options]

Builds a static ${TARGET_OS}/${TARGET_ARCH} binary of ${PACKAGE} into dist/.

Options:
  --version VERSION  Version stamped into the binary and the build manifest.
                     Defaults to the git description of the working tree.
  --out DIR          Output directory (default: <repo>/dist).
  --no-strip         Keep the symbol table and DWARF data.
  -h, --help         Show this help.

The build is offline: GOPROXY is set to "off" and GOTOOLCHAIN to "local", so a
missing dependency fails the build instead of reaching the network.
EOF
}

die() {
	printf '%s: %s\n' "${PROGRAM}" "$*" >&2
	exit 1
}

note() {
	printf '  %s\n' "$*"
}

# --- options ---------------------------------------------------------------

while [ "$#" -gt 0 ]; do
	case "$1" in
	--version)
		[ "$#" -ge 2 ] || die '--version needs a value'
		VERSION="$2"
		shift 2
		;;
	--out)
		[ "$#" -ge 2 ] || die '--out needs a value'
		OUT_DIR="$2"
		shift 2
		;;
	--no-strip)
		STRIP=0
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		die "unknown option: $1 (try --help)"
		;;
	esac
done

# --- preconditions ---------------------------------------------------------

command -v go >/dev/null 2>&1 || die 'go is not installed or not on PATH'

[ -d "${REPO_ROOT}/${PACKAGE#./}" ] ||
	die "the ${PACKAGE} package does not exist yet in ${REPO_ROOT}; the build has nothing to compile"

cd "${REPO_ROOT}"

# A version is required for a deliverable release: an unversioned binary
# cannot be rolled back to a known good one.
if [ -z "${VERSION}" ]; then
	if VERSION="$(git describe --tags --always --dirty 2>/dev/null)" && [ -n "${VERSION}" ]; then
		:
	else
		VERSION='dev'
	fi
fi
VERSION="$(printf '%s' "${VERSION}" | tr -c 'A-Za-z0-9._+-' '-')"
[ -n "${VERSION}" ] || VERSION='dev'

COMMIT="$(git rev-parse --short HEAD 2>/dev/null || printf 'unknown')"
if [ -n "$(git status --porcelain 2>/dev/null || true)" ]; then
	COMMIT="${COMMIT}-dirty"
fi
BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
GO_VERSION="$(go version)"

# --- build -----------------------------------------------------------------

mkdir -p "${OUT_DIR}"
OUT_DIR="$(cd -- "${OUT_DIR}" && pwd)"
BINARY="${OUT_DIR}/${BINARY_NAME}"

LDFLAGS="-X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${BUILD_DATE}"
if [ "${STRIP}" -eq 1 ]; then
	LDFLAGS="-s -w ${LDFLAGS}"
fi

printf '%s: building %s (%s/%s, CGO disabled)\n' "${PROGRAM}" "${PACKAGE}" "${TARGET_OS}" "${TARGET_ARCH}"

# Extra flags are split on whitespace without globbing, so a stray "*" in
# GOFLAGS_EXTRA cannot expand into the working tree.
EXTRA_FLAGS=()
if [ -n "${GOFLAGS_EXTRA:-}" ]; then
	read -r -a EXTRA_FLAGS <<<"${GOFLAGS_EXTRA}"
fi

# GOPROXY=off and GOTOOLCHAIN=local make the build local-only: nothing is
# fetched, and no toolchain is downloaded. CGO_ENABLED=0 yields a static
# binary that runs in the device's vendor image without a libc.
GOOS="${TARGET_OS}" \
GOARCH="${TARGET_ARCH}" \
CGO_ENABLED=0 \
GOPROXY=off \
GOTOOLCHAIN=local \
	go build -trimpath -ldflags "${LDFLAGS}" "${EXTRA_FLAGS[@]+"${EXTRA_FLAGS[@]}"}" \
	-o "${BINARY}" "${PACKAGE}" ||
	die 'go build failed'

chmod 0755 "${BINARY}"
[ -s "${BINARY}" ] || die 'the build produced an empty file'

# --- checks ----------------------------------------------------------------

fail_checks=0

# The ELF magic is checked with the shell alone, so the check works on a
# machine without file(1) or readelf(1).
magic="$(od -An -tx1 -N4 "${BINARY}" | tr -d ' \n')"
if [ "${magic}" != '7f454c46' ]; then
	printf '%s: FAIL the output is not an ELF file\n' "${PROGRAM}" >&2
	fail_checks=1
fi

arch=''
if command -v readelf >/dev/null 2>&1; then
	arch="$(readelf -h "${BINARY}" 2>/dev/null | sed -n 's/.*Machine: *//p' | tr -d '\r')"
elif command -v file >/dev/null 2>&1; then
	arch="$(file -b "${BINARY}" 2>/dev/null)"
fi

if [ -n "${arch}" ]; then
	case "${arch}" in
	*AArch64* | *aarch64* | *ARM64*)
		note "architecture: ${arch}"
		;;
	*)
		printf '%s: FAIL expected an AArch64 binary, got: %s\n' "${PROGRAM}" "${arch}" >&2
		fail_checks=1
		;;
	esac
else
	note 'architecture: not checked (no readelf(1) or file(1) available)'
fi

if command -v readelf >/dev/null 2>&1; then
	if readelf -l "${BINARY}" 2>/dev/null | grep -q 'interpreter'; then
		printf '%s: FAIL the binary wants a dynamic loader; rebuild with CGO_ENABLED=0\n' \
			"${PROGRAM}" >&2
		fail_checks=1
	else
		note 'linkage: static (no dynamic interpreter)'
	fi
fi

# The checksum is what the device side verifies before the binary is allowed
# to run, so it is written next to the binary in sha256sum(1) format.
sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	elif command -v openssl >/dev/null 2>&1; then
		openssl dgst -sha256 "$1" | awk '{print $NF}'
	else
		return 1
	fi
}

CHECKSUM="$(sha256_of "${BINARY}" || true)"
if [ -z "${CHECKSUM}" ]; then
	printf '%s: FAIL no SHA-256 tool (sha256sum, shasum or openssl) found\n' "${PROGRAM}" >&2
	fail_checks=1
else
	( cd "${OUT_DIR}" && printf '%s  %s\n' "${CHECKSUM}" "${BINARY_NAME}" >"${BINARY_NAME}.sha256" )
	note "sha256:   ${CHECKSUM}"
fi

[ "${fail_checks}" -eq 0 ] || die 'the built binary did not pass its checks'

# --- manifest --------------------------------------------------------------

SIZE_BYTES="$(wc -c <"${BINARY}" | tr -d ' ')"
{
	printf 'name: %s\n' "${BINARY_NAME}"
	printf 'version: %s\n' "${VERSION}"
	printf 'commit: %s\n' "${COMMIT}"
	printf 'built: %s\n' "${BUILD_DATE}"
	printf 'package: %s\n' "${PACKAGE}"
	printf 'goos: %s\n' "${TARGET_OS}"
	printf 'goarch: %s\n' "${TARGET_ARCH}"
	printf 'cgo: disabled\n'
	printf 'toolchain: %s\n' "${GO_VERSION}"
	printf 'size_bytes: %s\n' "${SIZE_BYTES}"
	printf 'sha256: %s\n' "${CHECKSUM}"
} >"${OUT_DIR}/${BINARY_NAME}.buildinfo"

# --- delivery note ---------------------------------------------------------

# The device API accepts a compose record, not a file drop, and a Linux
# execve argument is capped at 128 KiB with the whole argv+envp budget
# capped at ARG_MAX. This prints what the binary would cost as a base64
# environment payload so the delivery plan is never guessed.
ARG_MAX_VALUE="$(getconf ARG_MAX 2>/dev/null || printf 'unknown')"
if command -v gzip >/dev/null 2>&1 && command -v base64 >/dev/null 2>&1; then
	gz_size="$(gzip -9 -c "${BINARY}" | wc -c | tr -d ' ')"
	b64_size="$(gzip -9 -c "${BINARY}" | base64 | tr -d '\n' | wc -c | tr -d ' ')"
	printf 'delivery: %s bytes binary, %s bytes gzip, %s bytes base64 (ARG_MAX %s)\n' \
		"${SIZE_BYTES}" "${gz_size}" "${b64_size}" "${ARG_MAX_VALUE}"
	if [ "${ARG_MAX_VALUE}" != 'unknown' ] && [ "${b64_size}" -gt "${ARG_MAX_VALUE}" ]; then
		note 'the binary does not fit in an execve environment; use the staged release path in docs/deployment.md'
	fi
fi

printf '%s: wrote %s\n' "${PROGRAM}" "${BINARY}"
printf '%s: manifest %s\n' "${PROGRAM}" "${OUT_DIR}/${BINARY_NAME}.buildinfo"
