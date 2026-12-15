#!/usr/bin/env bash
# Wrap a signed Voxkite.app in a native, read-only macOS disk image.
set -euo pipefail

usage() {
	printf 'Usage: %s <Voxkite.app> <output.dmg> [ULMO|UDZO]\n' "$0"
}

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
	usage
	exit 0
fi
if [[ $# -lt 2 || $# -gt 3 ]]; then
	usage >&2
	exit 2
fi
app="${1%/}"
output="$2"
format="${3:-ULMO}"
case "$format" in
ULMO) image_args=(-format ULMO) ;;
UDZO) image_args=(-format UDZO -imagekey zlib-level=9) ;;
*) usage >&2; exit 2 ;;
esac
if [[ "$(basename "$app")" != Voxkite.app || ! -d "$app" || "$output" != *.dmg || -e "$output" || -L "$output" ]]; then
	echo 'Expected Voxkite.app and a new .dmg destination' >&2
	exit 2
fi
app="$(cd "$(dirname "$app")" && pwd)/Voxkite.app"
directory="$(cd "$(dirname "$output")" && pwd)"
output="$directory/$(basename "$output")"

codesign --verify --deep --strict "$app"
# Stage on the same volume so the final link is atomic and does not overwrite
# another process's output. Mount only our own image at a private location.
staging="$(mktemp -d "$directory/.voxkite-dmg.XXXXXX")"
mount_point="$staging/mount"
image="$staging/Voxkite.dmg"
mounted=0
cleanup() {
	if [[ "$mounted" == 1 ]]; then
		hdiutil detach "$mount_point" >/dev/null || return
	fi
	rm -rf "$staging"
}
trap cleanup EXIT
mkdir "$mount_point"
hdiutil create -quiet -volname VoxKite -srcfolder "$app" "${image_args[@]}" "$image"
hdiutil verify "$image"
hdiutil attach "$image" -readonly -nobrowse -noautoopen -mountpoint "$mount_point" >/dev/null
mounted=1
codesign --verify --deep --strict "$mount_point/Voxkite.app"
for bin in VoxkiteDesktop voxkite voxkite-worker; do
	cmp "$app/Contents/MacOS/$bin" "$mount_point/Voxkite.app/Contents/MacOS/$bin"
done
hdiutil detach "$mount_point" >/dev/null
mounted=0
ln -h "$image" "$output"
shasum -a 256 "$output"
stat -f '%z bytes' "$output"
