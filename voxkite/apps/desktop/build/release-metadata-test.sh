#!/usr/bin/env bash
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$here/release-metadata.sh"
for envvar in VERSION BUILD CHANNEL COMMIT ANNOUNCEMENT_URL ANNOUNCEMENT_KEY RELEASE_PAGE; do
	unset "VOXKITE_APP_$envvar"
done
load_release_metadata "$here"
[[ "$APP_VERSION/$APP_BUILD/$APP_CHANNEL" == 2.0.0/2001/preview ]]
[[ "$APP_UI_LDFLAGS" == *'services.appBuild=2001'* ]]
[[ "$APP_RUNTIME_LDFLAGS" == *'main.version=2.0.0'* ]]
[[ "$APP_UI_LDFLAGS" != *AnnouncementURL* ]]
(
	export VOXKITE_APP_VERSION=2.1.0 VOXKITE_APP_BUILD=2002 VOXKITE_APP_CHANNEL=stable VOXKITE_APP_COMMIT=abc123456789
	export VOXKITE_APP_ANNOUNCEMENT_URL=https://example.org/releases/update.json
	export VOXKITE_APP_RELEASE_PAGE=https://example.org/releases
	export VOXKITE_APP_ANNOUNCEMENT_KEY=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
	load_release_metadata "$here"
	[[ "$APP_UI_LDFLAGS" == *'services.appVersion=2.1.0'*'services.appCommit=abc123456789'*'services.appAnnouncementURL=https://example.org/releases/update.json'* ]]
	[[ "$APP_RUNTIME_LDFLAGS" == *'main.version=2.1.0'* ]]
)
for invalid in version build channel commit url ip partial; do
	(
		case "$invalid" in
			version) export VOXKITE_APP_VERSION=2.dev;;
			build) export VOXKITE_APP_BUILD=02001;;
			channel) export VOXKITE_APP_CHANNEL=weekly;;
			commit) export VOXKITE_APP_COMMIT=untagged;;
			url) export VOXKITE_APP_RELEASE_PAGE='http://example.org/releases';;
			ip) export VOXKITE_APP_RELEASE_PAGE='https://120.78.137.202/releases';;
			partial) export VOXKITE_APP_ANNOUNCEMENT_URL='https://example.org/releases/update.json';;
		esac
		if load_release_metadata "$here" 2>/dev/null; then
			echo "failed to reject invalid $invalid" >&2
			exit 1
		fi
	)
done
echo "release metadata tests passed"
