#!/usr/bin/env bash
#
# check-native-bundle.sh — packaging check of the native sherpa-onnx bundle
# (design task G00C, subtask G00C-1).
#
# The script inspects the prebuilt dynamic libraries that ship inside the
# sherpa-onnx-go platform module and a binary that links them, and reports
# whether the bundle can be shipped to a machine that is not the build
# machine.
#
# The check is read only. It never writes into the repository and never
# downloads anything: the bundle is read from the local Go module cache and
# the probe binary is built into a temporary directory that is removed when
# the script exits.
#
# Checks
#   1  bundle.files       the three dynamic libraries are present
#   2  arch.<lib>         lipo -archs matches the expected architecture
#   3  deps.<lib>         otool -L of every library uses no absolute path
#   4  install.<lib>      otool -D of every library is @rpath based
#   5  rpath.<lib>        the libraries resolve each other through @loader_path
#   6  binary.deps        the linked binary needs no absolute library
#   7  binary.rpath       the binary has no absolute search path
#   8  clean.first_run    the binary runs in a scrubbed environment
#   9  bundle.relocated   the bundle runs from a copied directory
#  10  codesign           the signing state of the binary (report only)
#
# Exit codes
#   0  every check passed
#   1  at least one check failed
#   2  the script was used wrongly, or the module cache does not hold the
#      bundle that this platform needs
#
# The output is stable: the same input produces the same output and the same
# exit code on every run. Temporary paths are printed as <tmp>.
#
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODULE_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

MODULE_PATH="github.com/k2-fsa/sherpa-onnx-go-macos/v2"
MODULE_VERSION="v2.0.3"
EXPECTED_ARCH=""
BINARY=""
USE_JSON=0
SKIP_BUILD=0
SKIP_CLEAN=0

PROBE_MARKER="sherpa-onnx="

TMP="$(mktemp -d "${TMPDIR:-/tmp}/voxkite-bundle-check.XXXXXX")"
cleanup() {
	rm -rf "$TMP"
}
trap cleanup EXIT

# The check results, kept as three parallel arrays so that the script works
# with the bash 3.2 of macOS.
CHECK_NAMES=()
CHECK_STATES=()
CHECK_DETAILS=()
FAILURES=0

log() {
	printf 'check-native-bundle: %s\n' "$*"
}

usage() {
	cat <<'EOF'
Usage: check-native-bundle.sh [options]

  --module-path <path>    platform module that ships the dynamic libraries
                          (default: github.com/k2-fsa/sherpa-onnx-go-macos/v2)
  --version <version>     version of that module (default: v2.0.3)
  --module-cache <dir>    Go module cache (default: go env GOMODCACHE)
  --arch <arch>           architecture to check (default: the architecture of
                          the host, one of x86_64, arm64)
  --binary <path>         check this linked binary instead of the probe that
                          the script builds
  --no-build              do not build the probe binary
  --skip-clean            do not run the two first run checks
  --json                  print the result as JSON
  -h, --help              print this text
EOF
}

die() {
	printf 'check-native-bundle: ERROR: %s\n' "$*" >&2
	exit 2
}

# record adds one check result to the report.
record() {
	CHECK_NAMES+=("$1")
	CHECK_STATES+=("$2")
	CHECK_DETAILS+=("$3")
	case "$2" in
	FAIL)
		FAILURES=$((FAILURES + 1))
		;;
	esac
}

# normalize replaces the temporary directory by a stable placeholder so that
# two runs of the script print the same text.
normalize() {
	printf '%s' "$1" | sed -e "s|$TMP|<tmp>|g"
}

# arch_dir maps a Go architecture to the directory of the platform module.
arch_dir() {
	case "$1" in
	x86_64) printf 'x86_64-apple-darwin' ;;
	arm64) printf 'aarch64-apple-darwin' ;;
	*) return 1 ;;
	esac
}

# rpaths_of prints the LC_RPATH entries of a Mach-O file.
rpaths_of() {
	otool -l "$1" | awk '
		/cmd LC_RPATH/ {
			getline
			getline
			line = $0
			sub(/^[[:space:]]*path[[:space:]]+/, "", line)
			sub(/[[:space:]]*\(offset.*$/, "", line)
			print line
		}
	'
}

# install_name_of prints the install name of a dynamic library.
install_name_of() {
	otool -D "$1" | awk 'NR > 1 { print $1 }' | LC_ALL=C sort -u | tr '\n' ' ' | sed 's/ *$//'
}

# deps_of prints the dependencies of a Mach-O file.
deps_of() {
	otool -L "$1" | awk 'NR > 1 { print $1 }'
}

# is_system_path reports whether a path belongs to the operating system.
is_system_path() {
	case "$1" in
	/usr/lib/* | /System/* | /lib/*) return 0 ;;
	esac
	return 1
}

while [ $# -gt 0 ]; do
	case "$1" in
	--module-path)
		MODULE_PATH="$2"
		shift 2
		;;
	--version)
		MODULE_VERSION="$2"
		shift 2
		;;
	--module-cache)
		GOMODCACHE_OVERRIDE="$2"
		shift 2
		;;
	--arch)
		EXPECTED_ARCH="$2"
		shift 2
		;;
	--binary)
		BINARY="$2"
		shift 2
		;;
	--no-build)
		SKIP_BUILD=1
		shift
		;;
	--skip-clean)
		SKIP_CLEAN=1
		shift
		;;
	--json)
		USE_JSON=1
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		printf 'check-native-bundle: ERROR: unknown argument %s\n' "$1" >&2
		usage >&2
		exit 2
		;;
	esac
done

command -v lipo >/dev/null 2>&1 || die "lipo is not available"
command -v otool >/dev/null 2>&1 || die "otool is not available"
command -v go >/dev/null 2>&1 || die "go is not available"

MODULE_CACHE="${GOMODCACHE_OVERRIDE:-$(go env GOMODCACHE)}"
[ -n "$MODULE_CACHE" ] || die "the Go module cache is unknown"

if [ -z "$EXPECTED_ARCH" ]; then
	EXPECTED_ARCH="$(uname -m)"
fi
ARCH_DIR="$(arch_dir "$EXPECTED_ARCH")" || die "unsupported architecture $EXPECTED_ARCH"

BUNDLE_DIR="$MODULE_CACHE/$MODULE_PATH@$MODULE_VERSION/lib/$ARCH_DIR"
LIB_NAMES="libsherpa-onnx-c-api.dylib libsherpa-onnx-cxx-api.dylib libonnxruntime.dylib"

if [ ! -d "$BUNDLE_DIR" ]; then
	die "the bundle $BUNDLE_DIR is not in the module cache; run 'go mod download $MODULE_PATH@$MODULE_VERSION' first"
fi

if [ "$USE_JSON" -eq 0 ]; then
	log "module   $MODULE_PATH@$MODULE_VERSION"
	log "bundle   $(normalize "$BUNDLE_DIR")"
	log "arch     $EXPECTED_ARCH"
fi

# --- 1 bundle.files -------------------------------------------------------------
missing=""
for name in $LIB_NAMES; do
	[ -f "$BUNDLE_DIR/$name" ] || missing="$missing $name"
done
if [ -n "$missing" ]; then
	record bundle.files FAIL "missing:$missing"
else
	record bundle.files PASS "3 libraries present"
fi

# --- 2 arch.<lib> ---------------------------------------------------------------
for name in $LIB_NAMES; do
	path="$BUNDLE_DIR/$name"
	[ -f "$path" ] || continue
	archs="$(lipo -archs "$path" 2>/dev/null | tr ' ' '\n' | LC_ALL=C sort | tr '\n' ' ' | sed 's/ *$//')"
	if [ "$archs" = "$EXPECTED_ARCH" ]; then
		record "arch.$name" PASS "archs=$archs"
	else
		record "arch.$name" FAIL "archs=$archs want=$EXPECTED_ARCH"
	fi
done

# --- 3 deps.<lib> ---------------------------------------------------------------
for name in $LIB_NAMES; do
	path="$BUNDLE_DIR/$name"
	[ -f "$path" ] || continue
	absolute=""
	for dep in $(deps_of "$path"); do
		case "$dep" in
		@rpath/* | @loader_path/* | @executable_path/*) continue ;;
		esac
		if is_system_path "$dep"; then
			continue
		fi
		absolute="$absolute $dep"
	done
	if [ -n "$absolute" ]; then
		record "deps.$name" FAIL "absolute dependencies:$absolute"
	else
		record "deps.$name" PASS "no absolute dependency"
	fi
done

# --- 4 install.<lib> ------------------------------------------------------------
for name in $LIB_NAMES; do
	path="$BUNDLE_DIR/$name"
	[ -f "$path" ] || continue
	install="$(install_name_of "$path")"
	case "$install" in
	@rpath/*)
		record "install.$name" PASS "install_name=$install"
		;;
	"")
		record "install.$name" FAIL "the library has no install name"
		;;
	*)
		record "install.$name" FAIL "install_name=$install want=@rpath/..."
		;;
	esac
done

# --- 5 rpath.<lib> --------------------------------------------------------------
for name in $LIB_NAMES; do
	path="$BUNDLE_DIR/$name"
	[ -f "$path" ] || continue
	absolute=""
	found=0
	for rp in $(rpaths_of "$path"); do
		found=1
		case "$rp" in
		@loader_path | @loader_path/* | @executable_path | @executable_path/* | @rpath | @rpath/*)
			continue
			;;
		esac
		absolute="$absolute $rp"
	done
	if [ "$found" -eq 0 ]; then
		record "rpath.$name" FAIL "the library has no LC_RPATH"
	elif [ -n "$absolute" ]; then
		record "rpath.$name" FAIL "absolute search paths:$absolute"
	else
		record "rpath.$name" PASS "relative search paths"
	fi
done

# --- the binary that links the bundle -------------------------------------------
if [ -n "$BINARY" ]; then
	if [ ! -x "$BINARY" ]; then
		die "the binary $BINARY does not exist"
	fi
	BUILT_BINARY=0
else
	BUILT_BINARY=1
fi

if [ "$BUILT_BINARY" -eq 1 ] && [ "$SKIP_BUILD" -eq 0 ]; then
	cat >"$TMP/probe.go" <<'EOF'
// Command probe links the native sherpa-onnx library and reports its
// version. It is generated by check-native-bundle.sh and never committed.
package main

import (
	"fmt"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

func main() {
	fmt.Printf("sherpa-onnx=%s onnxruntime=%s\n", sherpa.GetVersion(), sherpa.GetOnnxruntimeVersion())
}
EOF
	if ! (cd "$MODULE_DIR" && go build -o "$TMP/probe" "$TMP/probe.go") >"$TMP/build.log" 2>&1; then
		log "the probe binary could not be built:"
		sed 's/^/  /' "$TMP/build.log" >&2
		die "cannot build the probe binary"
	fi
	BINARY="$TMP/probe"
elif [ "$BUILT_BINARY" -eq 1 ]; then
	die "--no-build needs --binary"
fi

# --- 6 binary.deps --------------------------------------------------------------
absolute=""
for dep in $(deps_of "$BINARY"); do
	case "$dep" in
	@rpath/* | @loader_path/* | @executable_path/*) continue ;;
	esac
	if is_system_path "$dep"; then
		continue
	fi
	absolute="$absolute $dep"
done
if [ -n "$absolute" ]; then
	record binary.deps FAIL "absolute dependencies:$absolute"
else
	record binary.deps PASS "no absolute dependency"
fi

# --- 7 binary.rpath -------------------------------------------------------------
absolute=""
for rp in $(rpaths_of "$BINARY"); do
	case "$rp" in
	@loader_path | @loader_path/* | @executable_path | @executable_path/* | @rpath | @rpath/*)
		continue
		;;
	esac
	absolute="$absolute $rp"
done
if [ -n "$absolute" ]; then
	record binary.rpath FAIL "absolute search paths:$(normalize "$absolute")"
else
	record binary.rpath PASS "no absolute search path"
fi

# --- 8 clean.first_run ----------------------------------------------------------
if [ "$SKIP_CLEAN" -eq 1 ]; then
	record clean.first_run SKIP "skipped by --skip-clean"
	record bundle.relocated SKIP "skipped by --skip-clean"
else
	mkdir -p "$TMP/home"
	clean_out="$TMP/clean.out"
	clean_err="$TMP/clean.err"
	set +e
	env -i HOME="$TMP/home" PATH=/usr/bin:/bin TMPDIR="$TMP" \
		"$BINARY" >"$clean_out" 2>"$clean_err"
	clean_status=$?
	set -e
	if [ "$clean_status" -ne 0 ]; then
		record clean.first_run FAIL "exit code $clean_status in a scrubbed environment"
	elif [ "$BUILT_BINARY" -eq 1 ] && ! grep -q "$PROBE_MARKER" "$clean_out"; then
		record clean.first_run FAIL "the probe did not report the native version"
	else
		record clean.first_run PASS "exit code 0 with an empty environment"
	fi

	# --- 9 bundle.relocated ----------------------------------------------------
	# Copy the bundle next to a copy of the binary, drop the absolute search
	# path of the copy and let it find the libraries through
	# @executable_path. A successful run proves that the libraries form a
	# relocatable group and that the packaging recipe works.
	if ! command -v install_name_tool >/dev/null 2>&1; then
		record bundle.relocated SKIP "install_name_tool is not available"
	else
		mkdir -p "$TMP/bundle/lib" "$TMP/bundle/bin" "$TMP/relhome"
		cp "$BUNDLE_DIR"/*.dylib "$TMP/bundle/lib/"
		cp "$BINARY" "$TMP/bundle/bin/probe"
		for rp in $(rpaths_of "$TMP/bundle/bin/probe"); do
			case "$rp" in
			@loader_path | @loader_path/* | @executable_path | @executable_path/* | @rpath | @rpath/*)
				continue
				;;
			esac
			install_name_tool -delete_rpath "$rp" "$TMP/bundle/bin/probe" 2>/dev/null || true
		done
		install_name_tool -add_rpath "@executable_path/../lib" "$TMP/bundle/bin/probe"
		rel_out="$TMP/relocated.out"
		rel_err="$TMP/relocated.err"
		set +e
		env -i HOME="$TMP/relhome" PATH=/usr/bin:/bin TMPDIR="$TMP" \
			DYLD_PRINT_LIBRARIES=1 \
			"$TMP/bundle/bin/probe" >"$rel_out" 2>"$rel_err"
		rel_status=$?
		set -e
		loaded=""
		physical="$(cd "$TMP" && pwd -P)"
		if grep -q "$physical/bundle/lib/libsherpa-onnx-c-api.dylib" "$rel_err"; then
			loaded=yes
		else
			loaded=no
		fi
		if [ "$rel_status" -ne 0 ]; then
			record bundle.relocated FAIL "exit code $rel_status from the copied bundle"
		elif [ "$BUILT_BINARY" -eq 1 ] && ! grep -q "$PROBE_MARKER" "$rel_out"; then
			record bundle.relocated FAIL "the copied bundle did not report the native version"
		elif [ "$loaded" = no ]; then
			record bundle.relocated FAIL "the libraries were not loaded from the copied bundle"
		else
			record bundle.relocated PASS "the copied bundle runs and loads its own libraries"
		fi
	fi
fi

# --- 10 codesign ----------------------------------------------------------------
# The signing and notarization flow is only investigated here. The script
# reports the state of the binary and the verdict of Gatekeeper and never
# claims that a binary passed notarization.
if command -v codesign >/dev/null 2>&1; then
	sign_out="$(codesign -dv "$BINARY" 2>&1 || true)"
	case "$sign_out" in
	*"code object is not signed"*)
		sign_state="not signed"
		;;
	*)
		signature="$(printf '%s' "$sign_out" | sed -n 's/^Signature=//p')"
		sign_state="signature=$signature"
		;;
	esac
	gatekeeper="unknown"
	if command -v spctl >/dev/null 2>&1; then
		spctl_out="$(spctl -a -vvv -t install "$BINARY" 2>&1 || true)"
		gatekeeper="$(printf '%s' "$spctl_out" | tr '\n' ';' | sed 's/;$//')"
	fi
	record codesign INFO "$sign_state; Gatekeeper: $gatekeeper; notarization was not attempted"
else
	record codesign SKIP "codesign is not available"
fi

# --- report ---------------------------------------------------------------------
if [ "$USE_JSON" -eq 1 ]; then
	printf '{\n'
	printf '  "module": "%s@%s",\n' "$MODULE_PATH" "$MODULE_VERSION"
	printf '  "arch": "%s",\n' "$EXPECTED_ARCH"
	printf '  "checks": [\n'
	last=$((${#CHECK_NAMES[@]} - 1))
	i=0
	for name in "${CHECK_NAMES[@]}"; do
		detail="$(normalize "${CHECK_DETAILS[$i]}")"
		printf '    {"name": "%s", "state": "%s", "detail": "%s"}' \
			"$name" "${CHECK_STATES[$i]}" "$detail"
		if [ "$i" -lt "$last" ]; then
			printf ',\n'
		else
			printf '\n'
		fi
		i=$((i + 1))
	done
	printf '  ],\n'
	if [ "$FAILURES" -eq 0 ]; then
		printf '  "result": "PASS"\n'
	else
		printf '  "result": "FAIL",\n'
		printf '  "failures": %d\n' "$FAILURES"
	fi
	printf '}\n'
else
	for i in "${!CHECK_NAMES[@]}"; do
		printf '%-6s %-28s %s\n' "${CHECK_STATES[$i]}" "${CHECK_NAMES[$i]}" \
			"$(normalize "${CHECK_DETAILS[$i]}")"
	done
	if [ "$FAILURES" -eq 0 ]; then
		log "RESULT: PASS"
	else
		log "RESULT: FAIL ($FAILURES checks failed)"
	fi
fi

if [ "$FAILURES" -ne 0 ]; then
	exit 1
fi
exit 0
