#!/usr/bin/env bash
# Exercise the CI signing path without touching Keychain or real release files.
set -euo pipefail
root=$PWD
sandbox=$(mktemp -d "$root/.build/sign-test.XXXXXX")
trap 'rm -rf "$sandbox"' EXIT
cp Info.plist "$sandbox/"
cd "$sandbox"
mkdir dist .build
ln -s "$root/.build/artifacts" .build/artifacts
ln -s "$root/scripts" scripts

SPARKLE_PRIVATE_KEY=$(swift -e '
import CryptoKit
import Foundation
let key = Curve25519.Signing.PrivateKey()
try key.publicKey.rawRepresentation.base64EncodedString().write(toFile: "public", atomically: true, encoding: .utf8)
print(key.rawRepresentation.base64EncodedString())
')
test -n "$SPARKLE_PRIVATE_KEY"
plutil -replace SUPublicEDKey -string "$(cat public)" Info.plist
version=$(plutil -extract CFBundleShortVersionString raw Info.plist)
dmg="dist/Nodus-$version-macos-arm64.dmg"
printf 'synthetic update' > "$dmg"
SPARKLE_PRIVATE_KEY="$SPARKLE_PRIVATE_KEY" bash scripts/sign-update.sh
feed=dist/appcast.xml
xmllint --noout "$feed"
url=$(xmllint --xpath 'string(/rss/channel/item/enclosure/@url)' "$feed")
[[ "$url" == "https://github.com/maximmalchevsky/nodus/releases/download/v$version/${dmg##*/}" ]]
signature=$(xmllint --xpath 'string(/rss/channel/item/enclosure/@*[local-name()="edSignature"])' "$feed")
swift scripts/verify-update.swift "$(cat public)" "$signature" "$dmg"
printf 'modified' >> "$dmg"
if swift scripts/verify-update.swift "$(cat public)" "$signature" "$dmg" 2>/dev/null; then
    echo "Unexpected acceptance of a modified DMG" >&2
    exit 1
fi
echo "Update signing and tamper checks passed"
