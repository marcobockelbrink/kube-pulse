# kube-pulse iOS: codegen, Xcode project, tests.
# Run from the repo root: make -C apps/ios <target>

.PHONY: proto check-protoc tools project simulator test test-kit test-app test-watch watch-simulator ui-test ui-test-duo e2e check check-no-software-key check-debug-only-logging clean

PROTOC ?= protoc
# Expected protoc version: different protoc → different code → the drift check in CI
# fails. When switching, adjust it here and run `make proto` again.
PROTOC_VERSION := libprotoc 36.2
PROTO_ROOT := ../../proto
PROTOS := $(PROTO_ROOT)/kubepulse/v1/pulse.proto $(PROTO_ROOT)/kubepulse/v1/enroll.proto
KIT := KubePulseKit
GEN := $(KIT)/Sources/KubePulseKit/Generated
TOOLS := .tools
SIM_NAME ?= iPhone 17 Pro
SIM_OS ?= 27.3
SIM_TYPE ?= com.apple.CoreSimulator.SimDeviceType.iPhone-17-Pro
SIM_RUNTIME ?= com.apple.CoreSimulator.SimRuntime.iOS-27-3
DESTINATION ?= platform=iOS Simulator,name=$(SIM_NAME),OS=$(SIM_OS)

# Build the generators from the packages pinned in Package.resolved (not
# installed globally); the result is in .tools/bin, git-ignored.
tools:
	swift build -c release --package-path $(KIT) --scratch-path $(TOOLS)/build \
		--only-use-versions-from-resolved-file \
		--product protoc-gen-swift
	swift build -c release --package-path $(KIT) --scratch-path $(TOOLS)/build \
		--only-use-versions-from-resolved-file \
		--product protoc-gen-grpc-swift-2
	mkdir -p $(TOOLS)/bin
	cp "$$(swift build -c release --package-path $(KIT) --scratch-path $(TOOLS)/build --show-bin-path)/protoc-gen-swift" $(TOOLS)/bin/
	cp "$$(swift build -c release --package-path $(KIT) --scratch-path $(TOOLS)/build --show-bin-path)/protoc-gen-grpc-swift-2" $(TOOLS)/bin/

# Generate Swift code from proto/; the result is committed, so that CI and
# Xcode build without generators. Clients only, no server code.
check-protoc:
	@command -v $(PROTOC) >/dev/null || { echo "ERROR: $(PROTOC) not found (brew install protobuf)" >&2; exit 1; }
	@v="$$($(PROTOC) --version)"; [ "$$v" = "$(PROTOC_VERSION)" ] || { \
		echo "ERROR: protoc version '$$v', expected '$(PROTOC_VERSION)'. Adjust PROTOC_VERSION in apps/ios/Makefile and regenerate the code." >&2; exit 1; }

proto: check-protoc tools
	rm -f $(GEN)/*.swift
	mkdir -p $(GEN)
	$(PROTOC) -I $(PROTO_ROOT) \
		--plugin=protoc-gen-swift=$(TOOLS)/bin/protoc-gen-swift \
		--plugin=protoc-gen-grpc-swift=$(TOOLS)/bin/protoc-gen-grpc-swift-2 \
		--swift_out=$(GEN) --swift_opt=Visibility=Public,FileNaming=DropPath \
		--grpc-swift_out=$(GEN) --grpc-swift_opt=Visibility=Public,FileNaming=DropPath,Client=true,Server=false \
		$(PROTOS)

# Generate the Xcode project from project.yml (KubePulse.xcodeproj is git-ignored).
# Pass on Package.resolved from KubePulseKit, so that Xcode uses the same
# (transitive) versions as swift test.
RESOLVED_DIR := KubePulse.xcodeproj/project.xcworkspace/xcshareddata/swiftpm
# WATCH=NO: iPhone app without the watch app (only for experiments, not for the store).
WATCH ?= YES
project:
	@case "$(WATCH)" in YES|NO) ;; *) echo "ERROR: WATCH must be YES or NO, not '$(WATCH)'" >&2; exit 1 ;; esac
	WATCH=$(WATCH) xcodegen generate --spec project.yml
	mkdir -p $(RESOLVED_DIR)
	cp $(KIT)/Package.resolved $(RESOLVED_DIR)/Package.resolved

test: test-kit test-app

# Without the end-to-end test (which needs docker-lab, see `e2e`).
test-kit:
	cd $(KIT) && swift test --force-resolved-versions --skip KubePulseKitE2ETests

# Creates the test simulator if it does not exist for the runtime yet
# (for iOS 27.3 Xcode does not ship an "iPhone 17 Pro" by default).
simulator:
	@xcrun simctl list -j devices available | python3 -I -c 'import json,sys; d=json.load(sys.stdin)["devices"].get(sys.argv[1], []); sys.exit(0 if any(x["name"] == sys.argv[2] for x in d) else 1)' "$(SIM_RUNTIME)" "$(SIM_NAME)" \
		|| xcrun simctl create "$(SIM_NAME)" "$(SIM_TYPE)" "$(SIM_RUNTIME)"

# Simulator tests signed ad hoc (identity "-", without team and profile): only then
# does Xcode embed the entitlements, and the keychain in the simulator does not
# answer with -34018 (errSecMissingEntitlement). No certificates/secrets needed;
# applies only to this simulator run, device builds are not affected.
SIM_SIGNING := CODE_SIGN_IDENTITY=- CODE_SIGN_STYLE=Manual DEVELOPMENT_TEAM= PROVISIONING_PROFILE_SPECIFIER=

test-app: project simulator
	xcodebuild test -project KubePulse.xcodeproj -scheme KubePulse \
		-destination '$(DESTINATION)' \
		-skip-testing:KubePulseUITests \
		-onlyUsePackageVersionsFromResolvedFile \
		$(SIM_SIGNING)

# Watch app: separate simulator (different name, different platform than test-app), so it does not collide with the
# iPhone tests. It is created when needed in the latest installed watchOS runtime.
WATCH_SIM_NAME ?= KP Watch Tests
WATCH_SIM_TYPE ?= com.apple.CoreSimulator.SimDeviceType.Apple-Watch-Series-11-42mm
WATCH_SIM = scripts/watch-simulator.sh '$(WATCH_SIM_NAME)' '$(WATCH_SIM_TYPE)'

watch-simulator:
	@$(WATCH_SIM)

test-watch: project
	@[ "$(WATCH)" = YES ] || { echo "ERROR: test-watch needs the watch app (WATCH=YES)" >&2; exit 1; }
	id="$$($(WATCH_SIM))" && xcodebuild test -project KubePulse.xcodeproj -scheme Watch \
		-destination "platform=watchOS Simulator,id=$$id" \
		-onlyUsePackageVersionsFromResolvedFile \
		$(SIM_SIGNING)

# UI tour (smoke test) in the simulator: demo data via `-KPDemo mixed`, without network and keychain.
ui-test: project simulator
	xcodebuild test -project KubePulse.xcodeproj -scheme KubePulse \
		-destination '$(DESTINATION)' \
		-only-testing:KubePulseUITests \
		-onlyUsePackageVersionsFromResolvedFile \
		$(SIM_SIGNING)

# UI tour and folding (FoldTests) on the iPhone Duo; not in CI, because the one Mac is busy enough.
ui-test-duo:
	$(MAKE) ui-test SIM_NAME="iPhone Duo" SIM_TYPE=com.apple.CoreSimulator.SimDeviceType.iPhone-Duo

# End to end in the simulator against docker-lab + dev Keycloak (opt-in, never in CI).
# For the variables see Tests/KubePulseKitE2ETests/DockerLabE2ETests.swift. xcodebuild
# only passes TEST_RUNNER_* variables (without the prefix) on to the test; they are
# exported here, so that passwords appear neither in the command nor in the output.
E2E_VARS := KUBE_PULSE_E2E_ISSUER KUBE_PULSE_E2E_PULSE_ADDR KUBE_PULSE_E2E_ENROLL_ADDR \
	KUBE_PULSE_E2E_SERVER_CA KUBE_PULSE_E2E_ALICE_PASSWORD KUBE_PULSE_E2E_BOB_PASSWORD

# With two or more products in the package, the scheme with the tests is called KubePulseKit-Package.
e2e: simulator
	@$(foreach v,$(E2E_VARS),export TEST_RUNNER_$(v)="$${$(v)-}";) \
	cd $(KIT) && xcodebuild test -scheme KubePulseKit-Package \
		-destination '$(DESTINATION)' \
		-only-testing:KubePulseKitE2ETests \
		-onlyUsePackageVersionsFromResolvedFile

# The device build must not contain SimulatorSoftwareKeyProvider (with control check).
check-no-software-key:
	WATCH=$(WATCH) scripts/check-no-software-key.sh

# Logger/os_log/signposts only under #if DEBUG (release logs nothing).
check-debug-only-logging:
	scripts/check-debug-only-logging.sh

# Everything CI checks: tests + key protection + logging only in debug.
check: check-debug-only-logging test test-watch ui-test check-no-software-key

clean:
	rm -rf $(TOOLS) build DerivedData $(KIT)/.build KubePulse.xcodeproj
