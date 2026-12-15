#!/usr/bin/env bash
#
# package-macos.sh — 构建并重定位 Voxkite Desktop V2 macOS .app 安装包
#
# 用法：
#   package-macos.sh [--output /path/to/Voxkite.app]
#
# 默认输出路径：/tmp/voxkite-desktop-dist/Voxkite.app
#

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DESKTOP_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
VOXKITE_DIR="$(cd "$DESKTOP_DIR/../.." && pwd)"
REPO_ROOT="$(cd "$VOXKITE_DIR/.." && pwd)"
source "$SCRIPT_DIR/release-metadata.sh"

OUTPUT_APP="/tmp/voxkite-desktop-dist/Voxkite.app"
SKIP_FRONTEND=0
SLIM=0

while [ $# -gt 0 ]; do
	case "$1" in
	--output|-o)
		OUTPUT_APP="$2"
		shift 2
		;;
	--slim)
		SLIM=1
		shift
		;;
	--skip-frontend)
		SKIP_FRONTEND=1
		shift
		;;
	-h|--help)
		echo "Usage: $0 [--output /path/to/Voxkite.app] [--skip-frontend] [--slim]"
		exit 0
		;;
	*)
		if [[ "$1" != -* ]]; then
			OUTPUT_APP="$1"
			shift
		else
			echo "ERROR: unknown argument: $1" >&2
			exit 2
		fi
		;;
	esac
done

load_release_metadata "$REPO_ROOT"

ARCH="$(uname -m)"
case "$ARCH" in
x86_64)
	GOARCH_TARGET="amd64"
	SHERPA_ARCH_DIR="x86_64-apple-darwin"
	;;
arm64)
	GOARCH_TARGET="arm64"
	SHERPA_ARCH_DIR="aarch64-apple-darwin"
	;;
*)
	echo "ERROR: unsupported macOS architecture: $ARCH" >&2
	exit 1
	;;
esac

log() {
	printf '[package-macos] %s\n' "$*"
}

# 1) 构建前端生产包
if [ "$SKIP_FRONTEND" -eq 0 ]; then
	log "Building frontend assets (pnpm build)..."
	(
		cd "$DESKTOP_DIR/frontend"
		if [ ! -d node_modules ]; then
			pnpm install --offline || pnpm install
		fi
		pnpm build
	)
fi

# 2) 准备 .app 目录结构
log "Preparing app bundle at $OUTPUT_APP..."
rm -rf "$OUTPUT_APP"
MACOS_DIR="$OUTPUT_APP/Contents/MacOS"
FRAMEWORKS_DIR="$OUTPUT_APP/Contents/Frameworks"
RESOURCES_DIR="$OUTPUT_APP/Contents/Resources"
mkdir -p "$MACOS_DIR" "$FRAMEWORKS_DIR" "$RESOURCES_DIR"

# 3) 构建无推理 CGO 的 Voxkite Desktop UI 主二进制（使用 VoxkiteDesktop 避免与 macOS 大小写不敏感文件系统上的 voxkite 冲突）
log "Building VoxkiteDesktop UI binary (darwin/$GOARCH_TARGET, no inference CGO)..."
(
	cd "$DESKTOP_DIR"
	GOOS=darwin GOARCH="$GOARCH_TARGET" CGO_ENABLED=1 go build -ldflags="$APP_UI_LDFLAGS" -o "$MACOS_DIR/VoxkiteDesktop" .
)

# 4) 构建 -tags native 的 voxkite 与 voxkite-worker
log "Building native voxkite & voxkite-worker (darwin/$GOARCH_TARGET, -tags native)..."
(
	cd "$VOXKITE_DIR"
	GOOS=darwin GOARCH="$GOARCH_TARGET" CGO_ENABLED=1 go build -tags native -ldflags="$APP_RUNTIME_LDFLAGS" -o "$MACOS_DIR/voxkite" ./cmd/voxkite
	GOOS=darwin GOARCH="$GOARCH_TARGET" CGO_ENABLED=1 go build -tags native -ldflags="$APP_RUNTIME_LDFLAGS" -o "$MACOS_DIR/voxkite-worker" ./cmd/voxkite-worker
)

# 5) 复制 sherpa-onnx 与 onnxruntime 动态库至 Contents/Frameworks/
GOMODCACHE="${GOMODCACHE:-$(go env GOMODCACHE)}"
SHERPA_MOD_VER="v2.0.3"
if [ -f "$VOXKITE_DIR/go.mod" ]; then
	DETECTED_VER="$(awk '/sherpa-onnx-go-macos\/v2/ { print $2; exit }' "$VOXKITE_DIR/go.mod" || true)"
	if [ -n "$DETECTED_VER" ]; then
		SHERPA_MOD_VER="$DETECTED_VER"
	fi
fi
SHERPA_LIB_DIR="$GOMODCACHE/github.com/k2-fsa/sherpa-onnx-go-macos/v2@$SHERPA_MOD_VER/lib/$SHERPA_ARCH_DIR"
if [ ! -d "$SHERPA_LIB_DIR" ]; then
	echo "ERROR: sherpa-onnx dylib directory not found: $SHERPA_LIB_DIR" >&2
	exit 1
fi

log "Copying native dylibs from $SHERPA_LIB_DIR..."
for dylib in libsherpa-onnx-c-api.dylib libsherpa-onnx-cxx-api.dylib libonnxruntime.dylib; do
	if [ ! -f "$SHERPA_LIB_DIR/$dylib" ]; then
		echo "ERROR: missing dylib: $SHERPA_LIB_DIR/$dylib" >&2
		exit 1
	fi
	cp -f "$SHERPA_LIB_DIR/$dylib" "$FRAMEWORKS_DIR/$dylib"
	chmod 755 "$FRAMEWORKS_DIR/$dylib"
	if [ "$SLIM" -eq 1 ]; then
		# Only strip local symbols from the copies; keep dynamic exports,
		# the pinned runtime itself and the unmodified Go module cache.
		exports_before="$(nm -gjU "$FRAMEWORKS_DIR/$dylib" | LC_ALL=C sort)"
		strip -x "$FRAMEWORKS_DIR/$dylib"
		exports_after="$(nm -gjU "$FRAMEWORKS_DIR/$dylib" | LC_ALL=C sort)"
		if [[ -z "$exports_before" || "$exports_before" != "$exports_after" ]]; then
			echo "ERROR: dynamic symbol set changed after stripping: $dylib" >&2
			exit 1
		fi
	fi
done

# 6) 清除 voxkite / voxkite-worker 绝对 LC_RPATH 并添加 @executable_path/../Frameworks
rewrite_rpath() {
	local bin="$1"
	local rpaths
	rpaths="$(otool -l "$bin" | awk '
		/cmd LC_RPATH/ {
			getline
			getline
			line = $0
			sub(/^[[:space:]]*path[[:space:]]+/, "", line)
			sub(/[[:space:]]*\(offset.*$/, "", line)
			print line
		}
	')"
	local has_frameworks=0
	while IFS= read -r rp; do
		[ -z "$rp" ] && continue
		if [ "$rp" = "@executable_path/../Frameworks" ]; then
			has_frameworks=1
			continue
		fi
		case "$rp" in
		/*)
			install_name_tool -delete_rpath "$rp" "$bin"
			;;
		esac
	done <<< "$rpaths"

	if [ "$has_frameworks" -eq 0 ]; then
		install_name_tool -add_rpath "@executable_path/../Frameworks" "$bin"
	fi
}

log "Rewriting LC_RPATH on voxkite & voxkite-worker..."
rewrite_rpath "$MACOS_DIR/voxkite"
rewrite_rpath "$MACOS_DIR/voxkite-worker"

# 7) 写入 Contents/Info.plist 与 Resources/
log "Writing Contents/Info.plist and copying Resources..."
cat > "$OUTPUT_APP/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>zh_CN</string>
	<key>CFBundleDisplayName</key>
	<string>Voxkite</string>
	<key>CFBundleExecutable</key>
	<string>VoxkiteDesktop</string>
	<key>CFBundleIconFile</key>
	<string>AppIcon</string>
	<key>CFBundleIdentifier</key>
	<string>com.voxkite.desktop</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>Voxkite</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>$APP_VERSION</string>
	<key>CFBundleVersion</key>
	<string>$APP_BUILD</string>
	<key>VoxkiteReleaseChannel</key>
	<string>$APP_CHANNEL</string>
	<key>VoxkiteSourceCommit</key>
	<string>$APP_COMMIT</string>
	<key>LSMinimumSystemVersion</key>
	<string>12.0</string>
	<key>NSHighResolutionCapable</key>
	<true/>
	<key>NSMicrophoneUsageDescription</key>
	<string>Voxkite 需要访问麦克风以进行本地实时语音识别、试音检测与系统级语音输入。</string>
	<key>NSAppleEventsUsageDescription</key>
	<string>Voxkite 需要辅助功能与事件权限以将语音识别结果安全投递到当前目标应用。</string>
</dict>
</plist>
PLIST

cp -f "$VOXKITE_DIR/models/catalog.json" "$RESOURCES_DIR/catalog.json"

# 生成 macOS AppIcon.icns（优先使用 brand/voxkite_app_icon.svg）
APP_ICON_SVG=""
if [ -f "$REPO_ROOT/brand/voxkite_app_icon.svg" ]; then
	APP_ICON_SVG="$REPO_ROOT/brand/voxkite_app_icon.svg"
elif [ -f "$REPO_ROOT/brand/voxkite_logo.svg" ]; then
	APP_ICON_SVG="$REPO_ROOT/brand/voxkite_logo.svg"
fi

if [ -n "$APP_ICON_SVG" ] && command -v sips >/dev/null 2>&1 && command -v iconutil >/dev/null 2>&1; then
	ICON_TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/voxkite-iconset.XXXXXX")"
	ICON_BASE_PNG=""
	if command -v rsvg-convert >/dev/null 2>&1; then
		ICON_BASE_PNG="$ICON_TMP_DIR/icon_1024.png"
		rsvg-convert -w 1024 -h 1024 "$APP_ICON_SVG" -o "$ICON_BASE_PNG"
	elif command -v qlmanage >/dev/null 2>&1; then
		qlmanage -t -s 1024 -o "$ICON_TMP_DIR" "$APP_ICON_SVG" >/dev/null 2>&1
		ICON_BASE_PNG="$ICON_TMP_DIR/$(basename "$APP_ICON_SVG").png"
	fi

	if [ -n "$ICON_BASE_PNG" ] && [ -f "$ICON_BASE_PNG" ]; then
		log "Generating AppIcon.icns from $APP_ICON_SVG..."
		ICONSET_DIR="$ICON_TMP_DIR/AppIcon.iconset"
		mkdir -p "$ICONSET_DIR"
		for size in 16 32 128 256 512; do
			sips -z "$size" "$size" "$ICON_BASE_PNG" --out "$ICONSET_DIR/icon_${size}x${size}.png" >/dev/null
			size2x=$((size * 2))
			sips -z "$size2x" "$size2x" "$ICON_BASE_PNG" --out "$ICONSET_DIR/icon_${size}x${size}@2x.png" >/dev/null
		done
		iconutil -c icns "$ICONSET_DIR" -o "$RESOURCES_DIR/AppIcon.icns"
	else
		log "WARN: failed to render PNG from $APP_ICON_SVG; skipping AppIcon.icns generation"
	fi
	rm -rf "$ICON_TMP_DIR"
fi

if [ -f "$REPO_ROOT/brand/voxkite_logo.svg" ]; then
	cp -f "$REPO_ROOT/brand/voxkite_logo.svg" "$RESOURCES_DIR/voxkite_logo.svg"
elif [ -f "$REPO_ROOT/prd/voxkite_logo.svg" ]; then
	cp -f "$REPO_ROOT/prd/voxkite_logo.svg" "$RESOURCES_DIR/voxkite_logo.svg"
elif [ -f "$DESKTOP_DIR/frontend/src/assets/voxkite_logo.svg" ]; then
	cp -f "$DESKTOP_DIR/frontend/src/assets/voxkite_logo.svg" "$RESOURCES_DIR/voxkite_logo.svg"
fi

# 8) 执行本地 ad-hoc 签名（无 Developer ID 证书时为 .app 生成稳定 Code Directory，便于 macOS TCC 正确识别权限）
if command -v codesign >/dev/null 2>&1; then
	log "Applying ad-hoc codesign to $OUTPUT_APP..."
	codesign --force --deep --sign - "$OUTPUT_APP"
fi

log "Package built successfully: $OUTPUT_APP"
