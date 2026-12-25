#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.."
root="$PWD"
version=$(bash scripts/release/version.sh)
minimum="${VOXKITE_RELEASE_OS:-15.0}"
[[ "$minimum" =~ ^[0-9]+\.[0-9]+$ ]]
case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  arm64) arch=arm64 ;;
  *) echo 'Unsupported Mac architecture' >&2; exit 1 ;;
esac
test "$arch" = "${VOXKITE_RELEASE_ARCH:-$arch}"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/voxkite-release.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
name="VoxKite-$version-macos-$arch"
mkdir -p "$tmp/package" "$tmp/extracted" "$tmp/home" release/out
app="$tmp/package/VoxKite.app"
export MACOSX_DEPLOYMENT_TARGET="$minimum"
export VOXKITE_PACKAGE_VERSION="$version"
bash voxkite/apps/desktop/build/package-macos.sh --skip-frontend --output "$app"
plist="$app/Contents/Info.plist"
plutil -replace CFBundleShortVersionString -string "$version" "$plist"
plutil -replace CFBundleVersion -string "$version" "$plist"
plutil -replace LSMinimumSystemVersion -string "$minimum" "$plist"
plutil -lint "$plist"
cp -f LICENSE NOTICE THIRD_PARTY_NOTICES.md "$app/Contents/Resources/"
cp -f docs/distribution/QUICKSTART.md "$tmp/package/README.md"
node scripts/release/copy-notices.mjs "$app/Contents/Resources/licenses"
# Resources and Info.plist are finalized before signing.
codesign --force --deep --sign - "$app"
archive="$root/release/out/$name.zip"
test ! -e "$archive"
ditto -c -k --sequesterRsrc --keepParent "$tmp/package" "$archive"
ditto -x -k "$archive" "$tmp/extracted"
packaged="$tmp/extracted/package/VoxKite.app"
test -d "$packaged"
python3 scripts/release/check-macos-app.py "$packaged" "$version" "$minimum" "$tmp/home" "$arch"
(
  cd release/out
  shasum -a 256 "$name.zip" > "$name.zip.sha256"
  shasum -a 256 -c "$name.zip.sha256"
)
