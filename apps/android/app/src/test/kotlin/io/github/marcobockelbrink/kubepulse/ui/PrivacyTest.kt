package io.github.marcobockelbrink.kubepulse.ui

import org.junit.Assert.assertEquals
import org.junit.Test

/** Wie iOS: Cluster-Inhalt nie in der App-Übersicht; bis Android 12L geht das nur mit FLAG_SECURE. */
class PrivacyTest {
    @Test
    fun oldAndroidUsesSecureFlagOutsideDemo() {
        assertEquals(WindowPrivacy(secureFlag = true, recentsScreenshots = false), windowPrivacy(29, isDemo = false))
        assertEquals(WindowPrivacy(secureFlag = true, recentsScreenshots = false), windowPrivacy(32, isDemo = false))
        // Erfundene Demo-Daten: Bildschirmfotos erlaubt.
        assertEquals(WindowPrivacy(secureFlag = false, recentsScreenshots = false), windowPrivacy(30, isDemo = true))
    }

    @Test
    fun android13HidesOnlyTheRecentsThumbnail() {
        assertEquals(WindowPrivacy(secureFlag = false, recentsScreenshots = false), windowPrivacy(33, isDemo = false))
        assertEquals(WindowPrivacy(secureFlag = false, recentsScreenshots = false), windowPrivacy(36, isDemo = true))
    }
}
