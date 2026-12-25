# Kube Pulse Android: Tests, Prüfungen, Bundle.
# Aufruf aus dem Repo-Wurzelverzeichnis: make -C apps/android <ziel>

.PHONY: test check bundle bundle-wear clean

GRADLE ?= ./gradlew
GRADLE_FLAGS ?= --no-daemon --stacktrace

# Nur Unit-Tests (JVM): :core, :shared, :app und :wear
test:
	$(GRADLE) $(GRADLE_FLAGS) :core:test :shared:testDebugUnitTest :app:testDebugUnitTest :wear:testDebugUnitTest

# Alles, was CI prüft: Tests, Lint, Debug-APKs, Release-Bundles von Handy und Uhr (unsigniert ohne KP_UPLOAD_KEYSTORE)
check:
	$(GRADLE) $(GRADLE_FLAGS) :core:test :shared:testDebugUnitTest :app:testDebugUnitTest :wear:testDebugUnitTest :shared:lintDebug :app:lintDebug :wear:lintDebug :app:checkDebugManifestPermissions :app:checkReleaseManifestPermissions :wear:checkDebugManifestPermissions :wear:checkReleaseManifestPermissions :app:assembleDebug :app:assembleDebugAndroidTest :wear:assembleDebug :app:bundleRelease :wear:bundleRelease

# Release-Bundle; signiert nur mit KP_UPLOAD_KEY_PASSWORD (siehe README), sonst unsigniert
bundle:
	$(GRADLE) $(GRADLE_FLAGS) :app:bundleRelease

# Dasselbe für die Uhr; eigener Code ab 1000001: make bundle-wear GRADLE_FLAGS="--no-daemon -Pkp.wearVersionCode=1000001"
bundle-wear:
	$(GRADLE) $(GRADLE_FLAGS) :wear:bundleRelease

clean:
	$(GRADLE) $(GRADLE_FLAGS) clean
