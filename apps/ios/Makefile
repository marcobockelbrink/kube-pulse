# kube-pulse iOS: Codegen, Xcode-Projekt, Tests.
# Aufruf aus dem Repo-Wurzelverzeichnis: make -C apps/ios <ziel>

.PHONY: proto check-protoc tools project simulator test test-kit test-app test-watch watch-simulator ui-test e2e check check-no-software-key check-debug-only-logging clean

PROTOC ?= protoc
# Erwartete protoc-Version: anderer protoc → anderer Code → Drift-Prüfung in CI
# schlägt an. Beim Wechsel hier anpassen und `make proto` neu laufen lassen.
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

# Generatoren aus den in Package.resolved gepinnten Paketen bauen (nicht
# global installiert); Ergebnis liegt git-ignoriert in .tools/bin.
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

# Swift-Code aus proto/ erzeugen; das Ergebnis wird committet, damit CI und
# Xcode ohne Generatoren bauen. Nur Clients, kein Server-Code.
check-protoc:
	@command -v $(PROTOC) >/dev/null || { echo "FEHLER: $(PROTOC) nicht gefunden (brew install protobuf)" >&2; exit 1; }
	@v="$$($(PROTOC) --version)"; [ "$$v" = "$(PROTOC_VERSION)" ] || { \
		echo "FEHLER: protoc-Version '$$v', erwartet '$(PROTOC_VERSION)'. PROTOC_VERSION in apps/ios/Makefile anpassen und Code neu erzeugen." >&2; exit 1; }

proto: check-protoc tools
	rm -f $(GEN)/*.swift
	mkdir -p $(GEN)
	$(PROTOC) -I $(PROTO_ROOT) \
		--plugin=protoc-gen-swift=$(TOOLS)/bin/protoc-gen-swift \
		--plugin=protoc-gen-grpc-swift=$(TOOLS)/bin/protoc-gen-grpc-swift-2 \
		--swift_out=$(GEN) --swift_opt=Visibility=Public,FileNaming=DropPath \
		--grpc-swift_out=$(GEN) --grpc-swift_opt=Visibility=Public,FileNaming=DropPath,Client=true,Server=false \
		$(PROTOS)

# Xcode-Projekt aus project.yml erzeugen (KubePulse.xcodeproj ist git-ignoriert)
# Package.resolved aus KubePulseKit mitgeben, damit Xcode dieselben
# (transitiven) Versionen nimmt wie swift test.
RESOLVED_DIR := KubePulse.xcodeproj/project.xcworkspace/xcshareddata/swiftpm
# WATCH=NO: iPhone-App ohne Uhr-App (eilige iPhone-Fixes, solange die Uhr-App nicht veröffentlicht ist).
WATCH ?= YES
project:
	@case "$(WATCH)" in YES|NO) ;; *) echo "FEHLER: WATCH muss YES oder NO sein, nicht '$(WATCH)'" >&2; exit 1 ;; esac
	WATCH=$(WATCH) xcodegen generate --spec project.yml
	mkdir -p $(RESOLVED_DIR)
	cp $(KIT)/Package.resolved $(RESOLVED_DIR)/Package.resolved

test: test-kit test-app

# Ohne den Ende-zu-Ende-Test (der braucht docker-lab, siehe `e2e`).
test-kit:
	cd $(KIT) && swift test --force-resolved-versions --skip KubePulseKitE2ETests

# Legt den Test-Simulator an, falls es ihn für die Laufzeit noch nicht gibt
# (Xcode bringt für iOS 27.3 kein „iPhone 17 Pro“ von Haus aus mit).
simulator:
	@xcrun simctl list -j devices available | python3 -I -c 'import json,sys; d=json.load(sys.stdin)["devices"].get(sys.argv[1], []); sys.exit(0 if any(x["name"] == sys.argv[2] for x in d) else 1)' "$(SIM_RUNTIME)" "$(SIM_NAME)" \
		|| xcrun simctl create "$(SIM_NAME)" "$(SIM_TYPE)" "$(SIM_RUNTIME)"

# Simulator-Tests ad-hoc signiert (Identität "-", ohne Team und Profil): nur so
# bettet Xcode die Entitlements ein, und die Keychain im Simulator antwortet
# nicht mit -34018 (errSecMissingEntitlement). Keine Zertifikate/Geheimnisse
# nötig; gilt nur für diesen Simulator-Lauf, Geräte-Builds bleiben unberührt.
SIM_SIGNING := CODE_SIGN_IDENTITY=- CODE_SIGN_STYLE=Manual DEVELOPMENT_TEAM= PROVISIONING_PROFILE_SPECIFIER=

test-app: project simulator
	xcodebuild test -project KubePulse.xcodeproj -scheme KubePulse \
		-destination '$(DESTINATION)' \
		-skip-testing:KubePulseUITests \
		-onlyUsePackageVersionsFromResolvedFile \
		$(SIM_SIGNING)

# Uhr-App: eigener Simulator (anderer Name, andere Plattform als test-app), daher keine Überschneidung mit den
# iPhone-Tests. Er wird bei Bedarf in der neuesten installierten watchOS-Laufzeit angelegt.
WATCH_SIM_NAME ?= KP Watch Tests
WATCH_SIM_TYPE ?= com.apple.CoreSimulator.SimDeviceType.Apple-Watch-Series-11-42mm
WATCH_SIM = scripts/watch-simulator.sh '$(WATCH_SIM_NAME)' '$(WATCH_SIM_TYPE)'

watch-simulator:
	@$(WATCH_SIM)

test-watch: project
	@[ "$(WATCH)" = YES ] || { echo "FEHLER: test-watch braucht die Uhr-App (WATCH=YES)" >&2; exit 1; }
	id="$$($(WATCH_SIM))" && xcodebuild test -project KubePulse.xcodeproj -scheme Watch \
		-destination "platform=watchOS Simulator,id=$$id" \
		-onlyUsePackageVersionsFromResolvedFile \
		$(SIM_SIGNING)

# UI-Rundgang (Rauchprobe) im Simulator: Demo-Daten per `-KPDemo mixed`, ohne Netz und Keychain.
ui-test: project simulator
	xcodebuild test -project KubePulse.xcodeproj -scheme KubePulse \
		-destination '$(DESTINATION)' \
		-only-testing:KubePulseUITests \
		-onlyUsePackageVersionsFromResolvedFile \
		$(SIM_SIGNING)

# Ende zu Ende im Simulator gegen docker-lab + Dev-Keycloak (opt-in, nie in der CI).
# Variablen siehe Tests/KubePulseKitE2ETests/DockerLabE2ETests.swift. xcodebuild
# reicht nur TEST_RUNNER_*-Variablen (ohne Präfix) an den Test weiter; sie werden
# hier exportiert, damit Passwörter weder im Befehl noch in der Ausgabe stehen.
E2E_VARS := KUBE_PULSE_E2E_ISSUER KUBE_PULSE_E2E_PULSE_ADDR KUBE_PULSE_E2E_ENROLL_ADDR \
	KUBE_PULSE_E2E_SERVER_CA KUBE_PULSE_E2E_ALICE_PASSWORD KUBE_PULSE_E2E_BOB_PASSWORD

# Das Schema mit den Tests heißt ab zwei Produkten im Paket KubePulseKit-Package.
e2e: simulator
	@$(foreach v,$(E2E_VARS),export TEST_RUNNER_$(v)="$${$(v)-}";) \
	cd $(KIT) && xcodebuild test -scheme KubePulseKit-Package \
		-destination '$(DESTINATION)' \
		-only-testing:KubePulseKitE2ETests \
		-onlyUsePackageVersionsFromResolvedFile

# Geräte-Build darf SimulatorSoftwareKeyProvider nicht enthalten (mit Gegenprobe).
check-no-software-key:
	WATCH=$(WATCH) scripts/check-no-software-key.sh

# Logger/os_log/Signposts nur unter #if DEBUG (Release protokolliert nichts).
check-debug-only-logging:
	scripts/check-debug-only-logging.sh

# Alles, was CI prüft: Tests + Schlüssel-Schutz + Protokollierung nur in Debug.
check: check-debug-only-logging test test-watch ui-test check-no-software-key

clean:
	rm -rf $(TOOLS) build DerivedData $(KIT)/.build KubePulse.xcodeproj
