#!/usr/bin/env bash
#
# fetch-models.sh — download the official models used by the Voxkite native
# smoke checks into a cache directory outside the repository.
#
# The cache directory is $VOXKITE_MODEL_CACHE, or
# $HOME/Library/Caches/voxkite/models when the variable is not set.
#
# Every download is pinned by SHA-256. The script is idempotent: when the
# cache already holds the expected files with the expected checksums, it
# verifies them and skips every download.
#
# Sources (all fetched and checked before this script was written, see
# docs/upstream-lock.md):
#   - sherpa-onnx GitHub release "asr-models"
#   - snakers4/silero-vad LICENSE on GitHub
#
set -euo pipefail

CACHE="${VOXKITE_MODEL_CACHE:-$HOME/Library/Caches/voxkite/models}"

SENSEVOICE_DIR="sensevoice-int8-2024-07-17"
SENSEVOICE_ARCHIVE="sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17.tar.bz2"
SENSEVOICE_URL="https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/${SENSEVOICE_ARCHIVE}"
SENSEVOICE_SHA256="7d1efa2138a65b0b488df37f8b89e3d91a60676e416f515b952358d83dfd347e"

SILERO_DIR="silero-vad"
SILERO_MODEL="silero_vad.onnx"
SILERO_URL="https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/${SILERO_MODEL}"
SILERO_SHA256="9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6"

SILERO_LICENSE_URL="https://raw.githubusercontent.com/snakers4/silero-vad/master/LICENSE"
SILERO_LICENSE_SHA256="2e63e9a38b6e8fc0c7bc37ce174caca1862870856c6daf5697cfb785e925520b"

FIXTURES_DIR="fixtures"
VAD_WAV="test_silero_vad.wav"
VAD_WAV_URL="https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/${VAD_WAV}"
VAD_WAV_SHA256="89f17d9c94c4b31eb320f424628bcbc920abaddbee6e2760fd868bfb1d9a2e47"

MANIFEST="CHECKSUMS.txt"

log() {
	printf 'fetch-models: %s\n' "$*"
}

fail() {
	printf 'fetch-models: ERROR: %s\n' "$*" >&2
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

# manifest_complete reports whether the cache already holds every file of the
# manifest with the recorded digest.
manifest_complete() {
	local manifest="$CACHE/$MANIFEST"
	[ -f "$manifest" ] || return 1
	( cd "$CACHE" && shasum -a 256 -c --quiet "$MANIFEST" ) >/dev/null 2>&1
}

mkdir -p "$CACHE"

if manifest_complete; then
	log "cache $CACHE is complete and verified; nothing to download"
	( cd "$CACHE" && shasum -a 256 -c "$MANIFEST" )
	exit 0
fi

# --- SenseVoice INT8 ------------------------------------------------------------
download "$SENSEVOICE_URL" "$CACHE/$SENSEVOICE_ARCHIVE" "$SENSEVOICE_SHA256"

log "extracting $SENSEVOICE_ARCHIVE"
STAGE="$(mktemp -d)"
tar -xjf "$CACHE/$SENSEVOICE_ARCHIVE" -C "$STAGE" --strip-components=1

# The INT8 archive ships only the quantized model. Keep the model, the tokens,
# the upstream license and the sample recordings; drop the conversion script.
mkdir -p "$CACHE/$SENSEVOICE_DIR/test_wavs"
cp "$STAGE/model.int8.onnx" "$CACHE/$SENSEVOICE_DIR/model.int8.onnx"
cp "$STAGE/tokens.txt" "$CACHE/$SENSEVOICE_DIR/tokens.txt"
cp "$STAGE/LICENSE" "$CACHE/$SENSEVOICE_DIR/LICENSE"
cp "$STAGE/README.md" "$CACHE/$SENSEVOICE_DIR/README.md"
cp "$STAGE"/test_wavs/*.wav "$CACHE/$SENSEVOICE_DIR/test_wavs/"
rm -rf "$STAGE"

# --- Silero VAD ----------------------------------------------------------------
download "$SILERO_URL" "$CACHE/$SILERO_DIR/$SILERO_MODEL" "$SILERO_SHA256"
download "$SILERO_LICENSE_URL" "$CACHE/$SILERO_DIR/LICENSE" "$SILERO_LICENSE_SHA256"

# --- upstream sample recording for the VAD probe --------------------------------
download "$VAD_WAV_URL" "$CACHE/$FIXTURES_DIR/$VAD_WAV" "$VAD_WAV_SHA256"

# --- checksum manifest ----------------------------------------------------------
log "writing $CACHE/$MANIFEST"
(
	cd "$CACHE" || exit 1
	find . -type f ! -name "$MANIFEST" ! -name '*.tmp' ! -name '*.part.*' | LC_ALL=C sort | while read -r file; do
		shasum -a 256 "$file"
	done
) >"$CACHE/$MANIFEST.tmp"
mv "$CACHE/$MANIFEST.tmp" "$CACHE/$MANIFEST"

log "SHA-256 of every retained file:"
( cd "$CACHE" && shasum -a 256 -c "$MANIFEST" )

log "model cache ready at $CACHE"
