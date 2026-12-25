#!/usr/bin/env bash
# Run from the macos directory after packaging the exact DMG to publish.
set -euo pipefail

signer=.build/artifacts/sparkle/Sparkle/bin/sign_update
version=$(plutil -extract CFBundleShortVersionString raw Info.plist)
build=$(plutil -extract CFBundleVersion raw Info.plist)
minimum=$(plutil -extract LSMinimumSystemVersion raw Info.plist)
bundle=$(plutil -extract CFBundleIdentifier raw Info.plist)
public_key=$(plutil -extract SUPublicEDKey raw Info.plist)
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ && "$build" =~ ^[1-9][0-9]*$ ]]
[[ "$minimum" =~ ^[0-9]+\.[0-9]+$ && "$bundle" == dev.nodus.macos ]]
archive="Nodus-$version-macos-arm64.dmg"
dmg="dist/$archive"
test -s "$dmg"
test -x "$signer"

# Only the tag signing step ever gets this environment variable.
key=${SPARKLE_PRIVATE_KEY:-}
unset SPARKLE_PRIVATE_KEY
sparkle() {
    if [[ -n "$key" ]]; then
        printf '%s\n' "$key" | "$signer" --ed-key-file - "$@"
    else
        "$signer" --account dev.nodus.macos.updates "$@"
    fi
}

if ! signature=$(sparkle -p "$dmg"); then
    echo "Sparkle could not sign the DMG. Check the Nodus signing key and permissions." >&2
    if [[ -z "$key" ]]; then printf '%s\n' "$signature" >&2; fi
    exit 1
fi
# Verify against the app's pinned public key, not just the key used to sign.
swift scripts/verify-update.swift "$public_key" "$signature" "$dmg"
size=$(stat -f %z "$dmg")
feed_dir=$(mktemp -d dist/.feed.XXXXXX)
trap 'rm -f "$feed_dir/appcast.xml"; rmdir "$feed_dir"' EXIT
feed="$feed_dir/appcast.xml"
cat > "$feed" <<XML
<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <title>Nodus for macOS</title>
    <sparkle:bundleIdentifier>$bundle</sparkle:bundleIdentifier>
    <item>
      <title>Nodus $version</title>
      <sparkle:version>$build</sparkle:version>
      <sparkle:shortVersionString>$version</sparkle:shortVersionString>
      <sparkle:minimumSystemVersion>$minimum</sparkle:minimumSystemVersion>
      <enclosure url="https://github.com/maximmalchevsky/nodus/releases/download/v$version/$archive"
                 length="$size" type="application/octet-stream" sparkle:edSignature="$signature"/>
    </item>
  </channel>
</rss>
XML
sparkle "$feed"
sparkle --verify "$feed"
mv "$feed" dist/appcast.xml
echo "Verified signed appcast for Nodus $version ($build)"
