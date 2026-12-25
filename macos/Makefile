CONFIGURATION ?= debug
VERSION ?=
ARCH ?= $(shell uname -m)
APP := dist/Nodus.app
CONTENTS := $(APP)/Contents
HELPER := $(CONTENTS)/Helpers/nodus-mac-helper
# Standalone SwiftPM can record the deployment target as the linked SDK.
# Keep the two distinct so AppKit selects the current system appearance.
MIN_OS := $(shell plutil -extract LSMinimumSystemVersion raw Info.plist)
SDK := $(shell xcrun --sdk macosx --show-sdk-version)
PLATFORM := -Xlinker -platform_version -Xlinker macos -Xlinker $(MIN_OS) -Xlinker $(SDK)
SWIFTPM := --disable-keychain --disable-netrc

.PHONY: build run test package

build:
	plutil -lint Info.plist
	swift build $(SWIFTPM) -j 3 -c "$(CONFIGURATION)" $(PLATFORM)
	mkdir -p "$(CONTENTS)/MacOS" "$(CONTENTS)/Helpers" "$(CONTENTS)/Resources"
	cp Info.plist "$(CONTENTS)/Info.plist"
	iconutil -c icns Nodus.iconset -o "$(CONTENTS)/Resources/Nodus.icns"
	bin="$$(swift build $(SWIFTPM) -c "$(CONFIGURATION)" --show-bin-path)" && \
		install -m 755 "$$bin/Nodus" "$(CONTENTS)/MacOS/Nodus" && \
		bash scripts/embed-sparkle.sh "$$bin" "$(CONTENTS)" && \
		ditto "$$bin/Nodus_Nodus.bundle" "$(CONTENTS)/Resources/Nodus_Nodus.bundle"
	go build -C .. -o "$(CURDIR)/$(HELPER)" ./cmd/nodus-mac-helper
	codesign --force --sign - "$(HELPER)"
	codesign --force --sign - "$(APP)"
	codesign --verify --deep --strict "$(APP)"
	touch "$(APP)"

run: build
	open -n "$(APP)"

test: build
	go test -C .. ./cmd/nodus-mac-helper
	go build -C .. -o "$(CURDIR)/.build/nodus-fixture" ./cmd/nodus-fixture
	NODUS_TEST_HELPER="$(CURDIR)/$(HELPER)" NODUS_TEST_FIXTURE="$(CURDIR)/.build/nodus-fixture" \
		swift test $(SWIFTPM) -j 3 --disable-xctest

package:
	@if [ -z "$(VERSION)" ]; then \
		echo "error: VERSION is required (e.g. make -C macos package VERSION=0.1.0 ARCH=arm64)" >&2; \
		exit 1; \
	fi
	./scripts/package.sh "$(VERSION)" "$(ARCH)" "$(MIN_OS)" "$(SDK)"
