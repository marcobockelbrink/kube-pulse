# Kube Pulse Android: tests, checks, bundle.
# Run from the repo root: make -C apps/android <target>

.PHONY: test check bundle bundle-wear clean

GRADLE ?= ./gradlew
GRADLE_FLAGS ?= --no-daemon --stacktrace

# Unit tests only (JVM): :core, :shared, :app and :wear
test:
	$(GRADLE) $(GRADLE_FLAGS) :core:test :shared:testDebugUnitTest :app:testDebugUnitTest :wear:testDebugUnitTest

# Everything CI checks: tests, lint, debug APKs, release bundles of phone and watch (unsigned without KP_UPLOAD_KEYSTORE)
check:
	$(GRADLE) $(GRADLE_FLAGS) :core:test :shared:testDebugUnitTest :app:testDebugUnitTest :wear:testDebugUnitTest :shared:lintDebug :app:lintDebug :wear:lintDebug :app:checkDebugManifestPermissions :app:checkReleaseManifestPermissions :wear:checkDebugManifestPermissions :wear:checkReleaseManifestPermissions :app:assembleDebug :app:assembleDebugAndroidTest :wear:assembleDebug :app:bundleRelease :wear:bundleRelease

# Release bundle; signed only with KP_UPLOAD_KEY_PASSWORD (see README), otherwise unsigned
bundle:
	$(GRADLE) $(GRADLE_FLAGS) :app:bundleRelease

# The same for the watch; its own version code from 1000001: make bundle-wear GRADLE_FLAGS="--no-daemon -Pkp.wearVersionCode=1000001"
bundle-wear:
	$(GRADLE) $(GRADLE_FLAGS) :wear:bundleRelease

clean:
	$(GRADLE) $(GRADLE_FLAGS) clean
