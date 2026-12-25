# Kube Pulse Android: Tests, Prüfungen, Bundle.
# Aufruf aus dem Repo-Wurzelverzeichnis: make -C apps/android <ziel>

.PHONY: test check bundle clean

GRADLE ?= ./gradlew
GRADLE_FLAGS ?= --no-daemon --stacktrace

# Nur Unit-Tests (JVM): :core, :shared und :app
test:
	$(GRADLE) $(GRADLE_FLAGS) :core:test :shared:testDebugUnitTest :app:testDebugUnitTest

# Alles, was CI prüft: Tests, Lint, Debug-APK, Release-Bundle (unsigniert ohne KP_UPLOAD_KEYSTORE)
check:
	$(GRADLE) $(GRADLE_FLAGS) :core:test :shared:testDebugUnitTest :app:testDebugUnitTest :shared:lintDebug :app:lintDebug :app:checkDebugManifestPermissions :app:checkReleaseManifestPermissions :app:assembleDebug :app:assembleDebugAndroidTest :app:bundleRelease

# Release-Bundle; signiert nur mit KP_UPLOAD_KEY_PASSWORD (siehe README), sonst unsigniert
bundle:
	$(GRADLE) $(GRADLE_FLAGS) :app:bundleRelease

clean:
	$(GRADLE) $(GRADLE_FLAGS) clean
