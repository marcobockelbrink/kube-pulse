package io.github.marcobockelbrink.kubepulse.core.push

import org.junit.Assert.assertEquals
import org.junit.Test

/** [PushText.sanitise] für alles, was die App von außen anzeigt: nichts Unsichtbares, nichts Halbes. */
class SanitiseTest {
    private fun clean(s: String, max: Int = 253) = PushText.sanitise(s, max)

    private fun cp(codePoint: Int) = String(Character.toChars(codePoint))

    /** Unsichtbare Formatzeichen (Kategorie Cf) trennen sichtbar, statt zwei Namen gleich aussehen zu lassen. */
    @Test
    fun zeroWidthAndFormatCharactersBecomeOneSpace() {
        for (c in listOf("​", "‌", "‍", "⁠", "﻿", "؜", "­")) {
            assertEquals("U+%04X".format(c[0].code), "ad min", clean("ad${c}min"))
        }
        assertEquals("web server", clean("web​‌‍⁠﻿؜­server"))
    }

    /** Unicode-Leerraum (geschütztes Leerzeichen, Geviert …) zählt wie ein Leerzeichen und wird zusammengezogen. */
    @Test
    fun unicodeWhitespaceCollapsesToOneSpace() {
        assertEquals("a b c", clean("a  b  　c"))
        assertEquals("a b", clean(" a  b "))
    }

    @Test
    fun onlyInvisibleCharactersBecomeEmpty() {
        assertEquals("", clean("​ ﻿ ‮"))
        assertEquals("", clean(""))
    }

    /** Ein halbes Surrogatpaar ist kein Zeichen. */
    @Test
    fun loneSurrogatesAreRemoved() {
        assertEquals("a b", clean("a\uD83Db"))
        assertEquals("a b", clean("a\uDE00b"))
        assertEquals("x", clean("\uDE00x\uD83D"))
    }

    /** Tag-Zeichen (U+E0001, U+E0020–U+E007F), private und nicht vergebene Codepoints. */
    @Test
    fun tagPrivateUseAndUnassignedCodePointsAreRemoved() {
        assertEquals("a b", clean("a" + cp(0xE0041) + cp(0xE0001) + "b"))
        assertEquals("a b", clean("ab"))
        assertEquals("a b", clean("a" + cp(0xF0000) + "b"))
        assertEquals("a b", clean("a͸b"))
    }

    /** Gewöhnliche Namen, Umlaute, kombinierende Zeichen und Emoji bleiben, wie sie sind. */
    @Test
    fun ordinaryTextIsKept() {
        val text = "Über-Café 😀 naïve_web-7d9f.example/app:1.2"
        assertEquals(text, clean(text))
    }

    /** Die Länge zählt in Codepoints nach dem Säubern; nie ein halbes Emoji, nie ein Leerzeichen am Ende. */
    @Test
    fun lengthLimitCountsCodePoints() {
        val emoji = "😀"
        assertEquals(emoji.repeat(3), clean(emoji.repeat(10), 3))
        assertEquals("a b", clean("a​  b c", 3))
        assertEquals("ab", clean("ab cd", 3))
        assertEquals("x".repeat(64), clean("x".repeat(1000), 64))
    }
}
