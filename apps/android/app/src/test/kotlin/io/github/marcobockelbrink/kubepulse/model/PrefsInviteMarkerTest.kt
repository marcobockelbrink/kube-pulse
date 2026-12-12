package io.github.marcobockelbrink.kubepulse.model

import android.content.SharedPreferences
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.IOException
import java.util.UUID

/** Der Vermerk meldet ein gescheitertes Speichern (`commit()` false) beim Hinzufügen und beim Entfernen. */
class PrefsInviteMarkerTest {
    /** Einstellungen im Speicher; [failCommit]: `commit()` liefert false und ändert nichts. */
    private class FakePrefs : SharedPreferences {
        val map = HashMap<String, String?>()
        var failCommit = false

        override fun getString(key: String?, defValue: String?) = map[key] ?: defValue
        override fun edit(): SharedPreferences.Editor = object : SharedPreferences.Editor {
            val pending = HashMap<String, String?>()
            override fun putString(key: String?, value: String?) = apply { pending[key!!] = value }
            override fun commit(): Boolean {
                if (failCommit) return false
                map.putAll(pending)
                return true
            }
            override fun apply() { commit() }
            override fun putStringSet(key: String?, values: MutableSet<String>?) = this
            override fun putInt(key: String?, value: Int) = this
            override fun putLong(key: String?, value: Long) = this
            override fun putFloat(key: String?, value: Float) = this
            override fun putBoolean(key: String?, value: Boolean) = this
            override fun remove(key: String?) = this
            override fun clear() = this
        }
        override fun getAll(): MutableMap<String, *> = map
        override fun getStringSet(key: String?, defValues: MutableSet<String>?) = defValues
        override fun getInt(key: String?, defValue: Int) = defValue
        override fun getLong(key: String?, defValue: Long) = defValue
        override fun getFloat(key: String?, defValue: Float) = defValue
        override fun getBoolean(key: String?, defValue: Boolean) = defValue
        override fun contains(key: String?) = key in map
        override fun registerOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) {}
        override fun unregisterOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) {}
    }

    @Test
    fun failedCommitIsReported() {
        val prefs = FakePrefs()
        val marker = PrefsInviteMarker { prefs }
        val id = UUID.randomUUID()
        prefs.failCommit = true
        assertTrue("Hinzufügen meldet den Fehler", runCatching { marker.add(id) }.exceptionOrNull() is IOException)
        assertEquals(emptyList<String>(), marker.entries())

        prefs.failCommit = false
        marker.add(id)
        assertEquals(listOf(id.toString()), marker.entries())
        prefs.failCommit = true
        assertTrue("Entfernen meldet den Fehler", runCatching { marker.remove(id.toString()) }.exceptionOrNull() is IOException)
        assertEquals("Eintrag bleibt", listOf(id.toString()), marker.entries())
    }
}
