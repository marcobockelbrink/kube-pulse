package io.github.marcobockelbrink.kubepulse.core.crypto

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class EcSignatureTest {
    private fun bytes(vararg b: Int) = ByteArray(b.size) { b[it].toByte() }

    @Test
    fun derToRawPadsTo32() {
        // r: 31 Byte (kurz, muss links aufgefüllt werden); s: 33 Byte mit führender 0x00 (hohes Bit).
        val r = ByteArray(31) { (it + 1).toByte() }
        val s = ByteArray(32) { (0x80 + it).toByte() }
        val der = bytes(0x30, 2 + 31 + 2 + 33, 0x02, 31) + r + bytes(0x02, 33, 0x00) + s

        val raw = EcSignature.derToRaw(der)

        assertEquals(64, raw.size)
        assertArrayEquals(bytes(0x00) + r, raw.copyOfRange(0, 32))
        assertArrayEquals(s, raw.copyOfRange(32, 64))

        // Kaputte DER-Signaturen werden abgelehnt, nicht still umgedeutet.
        for (bad in listOf(
            ByteArray(0),
            bytes(0x31, 0x06, 0x02, 0x01, 0x01, 0x02, 0x01, 0x01), // falsches Tag
            bytes(0x30, 0x07, 0x02, 0x01, 0x01, 0x02, 0x01, 0x01), // falsche Länge
            bytes(0x30, 0x03, 0x02, 0x01, 0x01), // s fehlt
            bytes(0x30, 0x23, 0x02, 0x21, 0x01) + ByteArray(32) + bytes(0x02, 0x00), // r > 32 Byte, s leer
        )) {
            assertThrows(KeyMaterialException::class.java) { EcSignature.derToRaw(bad) }
        }
    }
}
