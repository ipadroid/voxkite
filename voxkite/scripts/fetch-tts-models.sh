#!/usr/bin/env bash
#
# fetch-tts-models.sh — download the Kokoro text-to-speech model used by the
# Voxkite TTS checks into a cache directory outside the repository.
#
# The cache directory is $VOXKITE_MODEL_CACHE, or
# $HOME/Library/Caches/voxkite/models when the variable is not set.
#
# Every download is pinned by SHA-256. The script is idempotent: when the
# cache already holds the model files with the expected checksums, it verifies
# them and skips the download.
#
# Source (fetched and checked before this script was written, see
# docs/upstream-lock.md):
#   - sherpa-onnx GitHub release "tts-models", asset
#     kokoro-int8-multi-lang-v1_1.tar.bz2
#
set -euo pipefail

CACHE="${VOXKITE_MODEL_CACHE:-$HOME/Library/Caches/voxkite/models}"

KOKORO_DIR="kokoro-int8-multi-lang-v1_1"
KOKORO_ARCHIVE="kokoro-int8-multi-lang-v1_1.tar.bz2"
KOKORO_URL="https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models/${KOKORO_ARCHIVE}"
KOKORO_SHA256="259c9c8bc906d6078e4e0570421885dabb68b539c2f970fcbb890a58eeaf3e9c"

MANIFEST="CHECKSUMS-tts.txt"

# Files the runtime needs. The remaining files of the archive are kept as
# well so that the cache stays a faithful copy of the upstream release.
REQUIRED_FILES="
model.int8.onnx
voices.bin
tokens.txt
lexicon-us-en.txt
lexicon-zh.txt
LICENSE
"

log() {
	printf 'fetch-tts-models: %s\n' "$*"
}

fail() {
	printf 'fetch-tts-models: ERROR: %s\n' "$*" >&2
	exit 1
}

# sha256_of prints the SHA-256 of a file.
sha256_of() {
	shasum -a 256 "$1" | awk '{print $1}'
}

# matches_sha reports whether the file has the expected digest.
matches_sha() {
	local file="$1"
	local want="$2"
	[ -f "$file" ] || return 1
	[ "$(sha256_of "$file")" = "$want" ]
}

# download fetches url into dest and verifies its digest.
download() {
	local url="$1"
	local dest="$2"
	local want="$3"
	local tmp

	if matches_sha "$dest" "$want"; then
		log "already present and verified: $dest"
		return 0
	fi

	log "downloading $url"
	mkdir -p "$(dirname "$dest")"
	tmp="$(mktemp "${dest}.part.XXXXXX")"
	if ! curl -fL --retry 3 --retry-delay 2 -o "$tmp" "$url"; then
		rm -f "$tmp"
		fail "download failed: $url"
	fi
	if ! matches_sha "$tmp" "$want"; then
		rm -f "$tmp"
		fail "checksum mismatch for $url: got $(sha256_of "$tmp"), want $want"
	fi
	mv "$tmp" "$dest"
	log "downloaded $dest"
}

# required_files_present reports whether every file the runtime needs is on
# disk with the recorded digest.
required_files_present() {
	local manifest="$CACHE/$MANIFEST"
	[ -f "$manifest" ] || return 1
	local file
	for file in $REQUIRED_FILES; do
		[ -f "$CACHE/$KOKORO_DIR/$file" ] || return 1
	done
	( cd "$CACHE/$KOKORO_DIR" && shasum -a 256 -c --quiet "$manifest" ) >/dev/null 2>&1
}

mkdir -p "$CACHE"

if required_files_present; then
	log "model cache $CACHE holds a verified $KOKORO_DIR; nothing to download"
	( cd "$CACHE/$KOKORO_DIR" && shasum -a 256 -c "$CACHE/$MANIFEST" )
	exit 0
fi

download "$KOKORO_URL" "$CACHE/$KOKORO_ARCHIVE" "$KOKORO_SHA256"

log "extracting $KOKORO_ARCHIVE"
STAGE="$(mktemp -d)"
tar -xjf "$CACHE/$KOKORO_ARCHIVE" -C "$STAGE" --strip-components=1

rm -rf "$CACHE/$KOKORO_DIR"
mkdir -p "$CACHE/$KOKORO_DIR"
cp -R "$STAGE/." "$CACHE/$KOKORO_DIR/"
rm -rf "$STAGE"

for file in $REQUIRED_FILES; do
	[ -f "$CACHE/$KOKORO_DIR/$file" ] || fail "the archive does not contain $file"
done

log "writing $CACHE/$MANIFEST"
(
	cd "$CACHE/$KOKORO_DIR" || exit 1
	find . -type f ! -name '*.tmp' ! -name '*.part.*' | LC_ALL=C sort | while read -r entry; do
		shasum -a 256 "$entry"
	done
) >"$CACHE/$MANIFEST.tmp"
mv "$CACHE/$MANIFEST.tmp" "$CACHE/$MANIFEST"

log "SHA-256 of every retained file:"
( cd "$CACHE/$KOKORO_DIR" && shasum -a 256 -c "$CACHE/$MANIFEST" )

log "model cache ready at $CACHE/$KOKORO_DIR"
