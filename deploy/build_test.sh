#!/usr/bin/env bash
#
# Tests for deploy/build.sh.
#
# The test is self-contained: it builds a throwaway fixture module in a
# temporary directory and runs the real build script against it. It never
# touches the repository's own dist/ directory, never contacts a device and
# never reads a credential file.
#
# Usage:
#   deploy/build_test.sh
#
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
BUILD_SH="${SCRIPT_DIR}/build.sh"
PROGRAM='build_test.sh'

passed=0
failed=0

ok() {
	passed=$((passed + 1))
	printf '  ok    %s\n' "$*"
}

fail() {
	failed=$((failed + 1))
	printf '  FAIL  %s\n' "$*" >&2
}

check() {
	# check <description> <command...>
	local description="$1"
	shift
	if "$@" >/dev/null 2>&1; then
		ok "${description}"
	else
		fail "${description}"
	fi
}

fixture=''

cleanup() {
	[ -n "${fixture}" ] && [ -d "${fixture}" ] && rm -rf "${fixture}"
	return 0
}
trap cleanup EXIT

# --- 1. the script itself ---------------------------------------------------

printf '%s: static checks\n' "${PROGRAM}"

check 'build.sh is present' test -f "${BUILD_SH}"

if bash -n "${BUILD_SH}" 2>/dev/null; then
	ok 'build.sh passes a shell syntax check'
else
	fail 'build.sh passes a shell syntax check'
fi

if command -v shellcheck >/dev/null 2>&1; then
	if shellcheck "${BUILD_SH}"; then
		ok 'build.sh passes shellcheck'
	else
		fail 'build.sh passes shellcheck'
	fi
else
	printf '  skip  shellcheck is not installed\n'
fi

# A missing package must fail loudly instead of building something else.
missing_dir="$(mktemp -d)"
mkdir -p "${missing_dir}/deploy"
cp "${BUILD_SH}" "${missing_dir}/deploy/build.sh"
if ( cd "${missing_dir}" && bash deploy/build.sh >/dev/null 2>&1 ); then
	fail 'the build refuses to run without cmd/pocket-console'
else
	ok 'the build refuses to run without cmd/pocket-console'
fi
rm -rf "${missing_dir}"

# --- 2. a real build --------------------------------------------------------

printf '%s: build\n' "${PROGRAM}"

if ! command -v go >/dev/null 2>&1; then
	printf '  skip  the Go toolchain is not installed\n'
	printf '%s: %d passed, %d failed\n' "${PROGRAM}" "${passed}" "${failed}"
	[ "${failed}" -eq 0 ]
	exit
fi

fixture="$(mktemp -d)"
mkdir -p "${fixture}/cmd/pocket-console/web" "${fixture}/deploy"
cp "${BUILD_SH}" "${fixture}/deploy/build.sh"
printf 'module pocket-console\n\ngo 1.26\n' >"${fixture}/go.mod"
cat >"${fixture}/cmd/pocket-console/main.go" <<'EOF'
package main

import (
	_ "embed"
	"fmt"
)

//go:embed web/app.css
var css string

func main() {
	fmt.Println(len(css))
}
EOF
printf 'body{color:#123}\n' >"${fixture}/cmd/pocket-console/web/app.css"

out_dir="${fixture}/dist"
if ( cd "${fixture}" && bash deploy/build.sh --out "${out_dir}" >"${fixture}/build.log" 2>&1 ); then
	ok 'the build succeeds on a fixture module'
else
	fail 'the build succeeds on a fixture module'
	sed 's/^/        /' "${fixture}/build.log" >&2 || true
fi

binary="${out_dir}/pocket-console-linux-arm64"

check 'the binary is written' test -x "${binary}"
check 'the checksum file is written' test -f "${binary}.sha256"
check 'the build manifest is written' test -f "${binary}.buildinfo"

# The checksum file must be in sha256sum(1) format and must verify.
if command -v sha256sum >/dev/null 2>&1 && [ -d "${out_dir}" ]; then
	if ( cd "${out_dir}" && sha256sum -c "${binary}.sha256" >/dev/null 2>&1 ); then
		ok 'the checksum file verifies against the binary'
	else
		fail 'the checksum file verifies against the binary'
	fi
else
	printf '  skip  sha256sum is not installed\n'
fi

# The manifest must describe the build that was actually made.
manifest="${binary}.buildinfo"
if [ -f "${manifest}" ] &&
	grep -q '^goarch: arm64$' "${manifest}" &&
	grep -q '^goos: linux$' "${manifest}" &&
	grep -q '^cgo: disabled$' "${manifest}" &&
	grep -qE '^sha256: [0-9a-f]{64}$' "${manifest}"; then
	ok 'the manifest records the target and the checksum'
else
	fail 'the manifest records the target and the checksum'
fi

# The binary must really be an AArch64 ELF, and it must be static.
if [ -f "${binary}" ]; then
	magic="$(od -An -tx1 -N4 "${binary}" | tr -d ' \n')"
	if [ "${magic}" = '7f454c46' ]; then
		ok 'the binary carries the ELF magic'
	else
		fail 'the binary carries the ELF magic'
	fi
else
	fail 'the binary carries the ELF magic'
fi

if command -v readelf >/dev/null 2>&1; then
	machine="$(readelf -h "${binary}" 2>/dev/null | sed -n 's/.*Machine: *//p' | tr -d '\r')"
	case "${machine}" in
	*AArch64* | *aarch64* | *ARM64*) ok "the binary is an AArch64 executable (${machine})" ;;
	*) fail "the binary is an AArch64 executable (got: ${machine})" ;;
	esac

	if readelf -l "${binary}" 2>/dev/null | grep -q 'interpreter'; then
		fail 'the binary is statically linked'
	else
		ok 'the binary is statically linked'
	fi
else
	printf '  skip  readelf is not installed\n'
fi

# The build must not have needed the network: the module has no
# dependencies, and the script pins GOPROXY=off.
if grep -q 'GOPROXY=off' "${BUILD_SH}" && grep -q 'GOTOOLCHAIN=local' "${BUILD_SH}"; then
	ok 'the build is pinned to a local toolchain and no module proxy'
else
	fail 'the build is pinned to a local toolchain and no module proxy'
fi

printf '%s: %d passed, %d failed\n' "${PROGRAM}" "${passed}" "${failed}"
[ "${failed}" -eq 0 ]
