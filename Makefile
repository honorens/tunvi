# Development tasks; "make help" lists them.
VERSION := $(shell cat VERSION)
BUILD_NUMBER := $(shell awk -F. '{print $$1 * 10000 + $$2 * 100 + $$3}' VERSION)
SCRIPTS := install.sh setup.sh guard/guard.sh test/e2e.sh test/install.sh test/npm.sh ios/build-go.sh apple/check-ios-entitlements.sh $(wildcard scripts/*.sh macos/*.sh linux/*.sh)

.PHONY: help lint test test-macos-audio e2e cli app screenshots assets ios ios-server package-cli package-npm package-macos package-windows package-linux package-android clean

help: ## Show this list
	@awk -F ':.*## ' '/^[a-z0-9-]+:.*## / {printf "  %-18s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

lint: ## Check formatting and find mistakes (needs shellcheck and actionlint)
	@test -z "$$(gofmt -l .)" || { echo "run gofmt -w on:"; gofmt -l .; exit 1; }
	go vet ./...
	go tool staticcheck ./...
	go mod tidy -diff
	shellcheck $(SCRIPTS)
	actionlint

test: ## Unit tests
	go test -race ./...
	python3 -B -m unittest discover -s test -p '*_test.py'
	@if [ "$$(uname -s)" = Darwin ]; then $(MAKE) test-macos-audio; fi

test-macos-audio: ## Verify Apple audio lifecycle without accessing a microphone
	@set -eu; work=$$(mktemp -d); trap 'rm -rf "$$work"' EXIT; \
		xcrun clang -O2 -fobjc-arc -fmodules -framework AppKit -framework AVFoundation \
			-framework UniformTypeIdentifiers macos/AudioLifecycleTests.m -o "$$work/test"; \
		"$$work/test"

e2e: ## Tests with real containers (needs Docker)
	./test/e2e.sh
	./test/install.sh

cli: ## Build the command line app into dist/
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/tunvi ./cmd/tunvi

app: ## Run the graphical app
	go run ./cmd/tunvi-app

screenshots: ## Render the app screens for the documentation
	go test ./internal/gui -run TestScenes -count=1 -screenshots "$(CURDIR)/docs/images/screens"

assets: ## Rebuild the bundled fonts, flags and icons (needs fonttools and rsvg-convert)
	python3 scripts/assets.py

ios/Assets.xcassets/AppIcon.appiconset: cmd/tunvi-app/appicon.png
	mkdir -p $@
	cp $< $@/icon.png
	echo '{"images":[{"idiom":"universal","platform":"ios","size":"1024x1024","filename":"icon.png"}],"info":{"version":1,"author":"xcode"}}' > $@/Contents.json

ios: ios/Assets.xcassets/AppIcon.appiconset ## Generate the full iOS Xcode project (needs XcodeGen; DEVELOPMENT_TEAM=<id> to sign)
	cd ios && VERSION=$(VERSION) BUILD_NUMBER=$(BUILD_NUMBER) DEVELOPMENT_TEAM=$(DEVELOPMENT_TEAM) xcodegen generate

ios-server: ios/Assets.xcassets/AppIcon.appiconset ## Generate the Server-only iOS Xcode project (needs XcodeGen; DEVELOPMENT_TEAM=<id> to sign)
	cd ios && VERSION=$(VERSION) BUILD_NUMBER=$(BUILD_NUMBER) DEVELOPMENT_TEAM=$(DEVELOPMENT_TEAM) xcodegen generate --spec project-server.yml

package-cli package-npm package-macos package-windows package-linux package-android: package-%: ## Build release files into dist/
	./scripts/package.sh $*

clean: ## Remove build results
	rm -rf dist ios/Tunvi.xcodeproj ios/TunviServer.xcodeproj ios/Info.plist ios/Server-Info.plist ios/Assets.xcassets
