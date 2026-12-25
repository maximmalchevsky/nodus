#!/usr/bin/env bash
set -euo pipefail

bin="$1"
contents="$2"
framework="$contents/Frameworks/Sparkle.framework"
mkdir -p "$contents/Frameworks"
COPYFILE_DISABLE=1 ditto --norsrc --noextattr --noqtn "$bin/Sparkle.framework" "$framework"
codesign --verify --deep --strict "$framework"
install -m 644 .build/artifacts/sparkle/Sparkle/LICENSE "$contents/Resources/Sparkle-LICENSE.txt"
