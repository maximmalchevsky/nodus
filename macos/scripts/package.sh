#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 4 ]; then
    echo "usage: $0 <version> <arch> <min-os> <sdk>" >&2
    exit 1
fi

VERSION="$1"
ARCH="$2"
MIN_OS="$3"
SDK="$4"

if ! [[ "$VERSION" =~ ^[0-9]+(\.[0-9]+){0,2}(-[0-9A-Za-z.-]+)?$ ]]; then
    echo "error: invalid VERSION '$VERSION'" >&2
    exit 1
fi
if [[ "$VERSION" == *".."* ]]; then
    echo "error: invalid VERSION '$VERSION' (must not contain '..')" >&2
    exit 1
fi

case "$ARCH" in
    arm64)
        GOARCH="arm64"
        ;;
    *)
        echo "error: unsupported ARCH '$ARCH' (expected arm64)" >&2
        exit 1
        ;;
esac

HOST_ARCH="$(uname -m)"
if [ "$HOST_ARCH" != "$ARCH" ]; then
    echo "error: host architecture '$HOST_ARCH' does not match requested ARCH '$ARCH'" >&2
    exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
MACOS_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
REPO_ROOT="$(cd "$MACOS_DIR/.." && pwd)"

cd "$MACOS_DIR"

PLIST_SRC="$MACOS_DIR/Info.plist"
ICONSET_DIR="$MACOS_DIR/Nodus.iconset"
DIST_DIR="$MACOS_DIR/dist"
OUT_DMG="$DIST_DIR/Nodus-${VERSION}-macos-${ARCH}.dmg"

plutil -lint "$PLIST_SRC" >/dev/null

PLIST_VERSION="$(plutil -extract CFBundleShortVersionString raw "$PLIST_SRC")"
if [ "$PLIST_VERSION" != "$VERSION" ]; then
    echo "error: Info.plist CFBundleShortVersionString '$PLIST_VERSION' != VERSION '$VERSION'" >&2
    exit 1
fi

BUNDLE_EXEC="$(plutil -extract CFBundleExecutable raw "$PLIST_SRC")"
if [ "$BUNDLE_EXEC" != "Nodus" ]; then
    echo "error: Info.plist CFBundleExecutable '$BUNDLE_EXEC' != 'Nodus'" >&2
    exit 1
fi

ICON_FILE="$(plutil -extract CFBundleIconFile raw "$PLIST_SRC")"
if [ -z "$ICON_FILE" ]; then
    echo "error: Info.plist CFBundleIconFile is empty" >&2
    exit 1
fi
if [[ "$ICON_FILE" != *.icns ]]; then
    ICON_FILE="${ICON_FILE}.icns"
fi
if [ ! -d "$ICONSET_DIR" ]; then
    echo "error: missing iconset directory at $ICONSET_DIR" >&2
    exit 1
fi

STAGE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/nodus-package.XXXXXX")"
TMP_DMG=""
MOUNT_DIR=""

cleanup() {
    if [ -n "$MOUNT_DIR" ] && [ -d "$MOUNT_DIR" ]; then
        hdiutil detach "$MOUNT_DIR" -quiet 2>/dev/null || true
    fi
    if [ -n "$TMP_DMG" ] && [ -e "$TMP_DMG" ]; then
        rm -f "$TMP_DMG"
    fi
    if [ -d "$STAGE_DIR" ]; then
        rm -rf "$STAGE_DIR"
    fi
}
trap cleanup EXIT INT TERM

STAGE_APP="$STAGE_DIR/Nodus.app"
STAGE_CONTENTS="$STAGE_APP/Contents"
STAGE_MACOS="$STAGE_CONTENTS/MacOS"
STAGE_HELPERS="$STAGE_CONTENTS/Helpers"
STAGE_RESOURCES="$STAGE_CONTENTS/Resources"
STAGE_BIN="$STAGE_MACOS/Nodus"
STAGE_HELPER="$STAGE_HELPERS/nodus-mac-helper"
STAGE_FIXTURE="$STAGE_DIR/nodus-fixture"

PLATFORM=(-Xlinker -platform_version -Xlinker macos -Xlinker "$MIN_OS" -Xlinker "$SDK")

echo "Building Nodus release binary ($ARCH)..."
SWIFTPM=(--disable-keychain --disable-netrc)
swift build "${SWIFTPM[@]}" -j 3 -c release "${PLATFORM[@]}"
BIN_DIR="$(swift build "${SWIFTPM[@]}" -c release --show-bin-path)"

if [ ! -x "$BIN_DIR/Nodus" ]; then
    echo "error: missing built executable $BIN_DIR/Nodus" >&2
    exit 1
fi
if [ ! -d "$BIN_DIR/Nodus_Nodus.bundle" ]; then
    echo "error: missing resource bundle $BIN_DIR/Nodus_Nodus.bundle" >&2
    exit 1
fi

mkdir -p "$STAGE_MACOS" "$STAGE_HELPERS" "$STAGE_RESOURCES"
install -m 644 "$PLIST_SRC" "$STAGE_CONTENTS/Info.plist"
iconutil -c icns "$ICONSET_DIR" -o "$STAGE_RESOURCES/$ICON_FILE"
if [ ! -s "$STAGE_RESOURCES/$ICON_FILE" ]; then
    echo "error: generated icon missing or empty: $STAGE_RESOURCES/$ICON_FILE" >&2
    exit 1
fi

install -m 755 "$BIN_DIR/Nodus" "$STAGE_BIN"
bash "$SCRIPT_DIR/embed-sparkle.sh" "$BIN_DIR" "$STAGE_CONTENTS"
COPYFILE_DISABLE=1 ditto --norsrc --noextattr --noqtn "$BIN_DIR/Nodus_Nodus.bundle" "$STAGE_RESOURCES/Nodus_Nodus.bundle"

echo "Building nodus-mac-helper ($GOARCH)..."
CGO_ENABLED=0 GOOS=darwin GOARCH="$GOARCH" go build -C "$REPO_ROOT" -trimpath -o "$STAGE_HELPER" ./cmd/nodus-mac-helper
chmod 755 "$STAGE_HELPER"

# Remove any stray metadata files before signing.
find "$STAGE_APP" \( -name '.DS_Store' -o -name '._*' \) -delete

echo "Signing and verifying release bundle..."
codesign --force --sign - "$STAGE_HELPER"
codesign --force --sign - "$STAGE_APP"
codesign --verify --deep --strict "$STAGE_APP"

APP_ARCHS="$(lipo -archs "$STAGE_BIN")"
HELPER_ARCHS="$(lipo -archs "$STAGE_HELPER")"
if [ "$APP_ARCHS" != "$ARCH" ]; then
    echo "error: Nodus binary arch '$APP_ARCHS' != expected '$ARCH'" >&2
    exit 1
fi
if [ "$HELPER_ARCHS" != "$ARCH" ]; then
    echo "error: nodus-mac-helper binary arch '$HELPER_ARCHS' != expected '$ARCH'" >&2
    exit 1
fi

echo "Running Go helper tests..."
go test -C "$REPO_ROOT" ./cmd/nodus-mac-helper

echo "Building fixture and running Swift tests against signed release helper..."
CGO_ENABLED=0 GOOS=darwin GOARCH="$GOARCH" go build -C "$REPO_ROOT" -trimpath -o "$STAGE_FIXTURE" ./cmd/nodus-fixture
NODUS_TEST_HELPER="$STAGE_HELPER" NODUS_TEST_FIXTURE="$STAGE_FIXTURE" \
    swift test "${SWIFTPM[@]}" -j 3 --disable-xctest

mkdir -p "$DIST_DIR"
DMG_ROOT="$STAGE_DIR/dmg"
mkdir -p "$DMG_ROOT"
COPYFILE_DISABLE=1 ditto --norsrc --noextattr --noqtn "$STAGE_APP" "$DMG_ROOT/Nodus.app"
ln -s /Applications "$DMG_ROOT/Applications"
find "$DMG_ROOT" \( -name '.DS_Store' -o -name '._*' \) -delete
install -m 644 "$MACOS_DIR/FinderLayout.bin" "$DMG_ROOT/.DS_Store"

TMP_DMG="$DIST_DIR/.Nodus-${VERSION}-macos-${ARCH}.$$.dmg"
rm -f "$TMP_DMG"

echo "Creating DMG..."
hdiutil create -volname "Nodus $VERSION" -srcfolder "$DMG_ROOT" -ov -format UDZO "$TMP_DMG"

echo "Verifying DMG..."
hdiutil verify "$TMP_DMG"

MOUNT_DIR="$STAGE_DIR/mount"
mkdir -p "$MOUNT_DIR"
hdiutil attach -nobrowse -readonly -mountpoint "$MOUNT_DIR" "$TMP_DMG"

if [ ! -L "$MOUNT_DIR/Applications" ] || [ "$(readlink "$MOUNT_DIR/Applications")" != "/Applications" ]; then
    echo "error: DMG missing /Applications symlink" >&2
    exit 1
fi
for required in \
    "$MOUNT_DIR/Nodus.app/Contents/Info.plist" \
    "$MOUNT_DIR/Nodus.app/Contents/MacOS/Nodus" \
    "$MOUNT_DIR/Nodus.app/Contents/Frameworks/Sparkle.framework/Sparkle" \
    "$MOUNT_DIR/Nodus.app/Contents/Helpers/nodus-mac-helper" \
    "$MOUNT_DIR/Nodus.app/Contents/Resources/$ICON_FILE"; do
    if [ ! -e "$required" ]; then
        echo "error: DMG missing required entry: $required" >&2
        exit 1
    fi
done
if [ ! -d "$MOUNT_DIR/Nodus.app/Contents/Resources/Nodus_Nodus.bundle" ]; then
    echo "error: DMG missing Nodus_Nodus.bundle" >&2
    exit 1
fi
cmp "$MACOS_DIR/FinderLayout.bin" "$MOUNT_DIR/.DS_Store"
if find "$MOUNT_DIR" ! -path "$MOUNT_DIR/.DS_Store" \( -name '.DS_Store' -o -name '._*' -o -name 'nodus-fixture' -o -name '__MACOSX' -o -name '.build' \) | grep -q .; then
    echo "error: unwanted file found inside DMG" >&2
    exit 1
fi

codesign --verify --deep --strict "$MOUNT_DIR/Nodus.app"

MOUNTED_VERSION="$(plutil -extract CFBundleShortVersionString raw "$MOUNT_DIR/Nodus.app/Contents/Info.plist")"
if [ "$MOUNTED_VERSION" != "$VERSION" ]; then
    echo "error: DMG Info.plist CFBundleShortVersionString '$MOUNTED_VERSION' != '$VERSION'" >&2
    exit 1
fi
if [ ! -s "$MOUNT_DIR/Nodus.app/Contents/Resources/$ICON_FILE" ]; then
    echo "error: DMG icon missing or empty: $ICON_FILE" >&2
    exit 1
fi

python3 "$SCRIPT_DIR/check-launch.py" "$MOUNT_DIR/Nodus.app"
hdiutil detach "$MOUNT_DIR" -quiet
MOUNT_DIR=""

mv -f "$TMP_DMG" "$OUT_DMG"
TMP_DMG=""
echo "Created $OUT_DMG"
