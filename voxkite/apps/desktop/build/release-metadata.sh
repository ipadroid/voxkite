#!/usr/bin/env bash
# Shared package metadata for Info.plist and the Go binaries.
# Sourced by package-macos.sh; does not read a running app or remote service.

load_release_metadata() {
	local repo_root="$1"
	local field authority rest
	local domain='^([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z][A-Za-z0-9-]*(:443)?$'
	local component='(0|[1-9][0-9]{0,3})'
	APP_VERSION="${VOXKITE_APP_VERSION:-2.0.0}"
	APP_BUILD="${VOXKITE_APP_BUILD:-2001}"
	APP_CHANNEL="${VOXKITE_APP_CHANNEL:-preview}"
	APP_COMMIT="${VOXKITE_APP_COMMIT:-}"
	if [[ -z "$APP_COMMIT" ]]; then
		APP_COMMIT="$(git -C "$repo_root" rev-parse --short=12 HEAD 2>/dev/null || true)"
	fi
	APP_ANNOUNCEMENT_URL="${VOXKITE_APP_ANNOUNCEMENT_URL:-}"
	APP_ANNOUNCEMENT_KEY="${VOXKITE_APP_ANNOUNCEMENT_KEY:-}"
	APP_RELEASE_PAGE="${VOXKITE_APP_RELEASE_PAGE:-}"
	if [[ ! "$APP_VERSION" =~ ^$component\.$component\.$component$ || ! "$APP_BUILD" =~ ^[1-9][0-9]{0,3}$ ||
		! "$APP_CHANNEL" =~ ^(preview|stable)$ || -n "$APP_COMMIT" && ! "$APP_COMMIT" =~ ^[0-9a-f]{7,40}$ ]]; then
		echo "ERROR: invalid App version, build number, release channel, or commit" >&2
		return 2
	fi
	# No spaces or quotes in linker-injected values, and no unchecked
	# partial publisher configuration. The app also validates URLs at use.
	for field in "$APP_ANNOUNCEMENT_URL" "$APP_RELEASE_PAGE"; do
		if [[ -n "$field" ]]; then
			if [[ "$field" != https://* || "$field" == https:// || "$field" == *[[:space:]]* ||
				"$field" == *"'"* || "$field" == *'"'* || "$field" == *\\* ]]; then
				echo "ERROR: release URLs must be HTTPS without whitespace or quotes" >&2
				return 2
			fi
			rest="${field#https://}"
			authority="${rest%%/*}"
			if [[ ! "$authority" =~ $domain || "$rest" != */* || "$field" == *\?* || "$field" == *\#* ]]; then
				echo "ERROR: release URLs must use a public domain and a path, without query or fragment" >&2
				return 2
			fi
		fi
	done
	if [[ -n "$APP_ANNOUNCEMENT_URL$APP_ANNOUNCEMENT_KEY$APP_RELEASE_PAGE" ]] &&
		[[ -z "$APP_ANNOUNCEMENT_URL" || -z "$APP_RELEASE_PAGE" || ! "$APP_ANNOUNCEMENT_KEY" =~ ^[0-9a-f]{64}$ ]]; then
		echo "ERROR: configure announcement URL, Ed25519 public key and release page together" >&2
		return 2
	fi
	local pkg=github.com/ipadroid/voxkite/apps/desktop/services
	APP_UI_LDFLAGS="-s -w -X $pkg.appVersion=$APP_VERSION -X $pkg.appBuild=$APP_BUILD -X $pkg.appChannel=$APP_CHANNEL"
	[[ -z "$APP_COMMIT" ]] || APP_UI_LDFLAGS+=" -X $pkg.appCommit=$APP_COMMIT"
	if [[ -n "$APP_ANNOUNCEMENT_URL" ]]; then
		APP_UI_LDFLAGS+=" -X $pkg.appAnnouncementURL=$APP_ANNOUNCEMENT_URL -X $pkg.appAnnouncementKey=$APP_ANNOUNCEMENT_KEY -X $pkg.appReleasePage=$APP_RELEASE_PAGE"
	fi
	# CLI/Worker are separate executables. The desktop still reads its own
	# identity rather than inferring it from a connected runtime.
	APP_RUNTIME_LDFLAGS="-s -w -X main.version=$APP_VERSION"
}
