package io.github.marcobockelbrink.kubepulse.ui

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import javax.xml.parsers.DocumentBuilderFactory

/** Deutsch und Englisch haben dieselben Texte (Schlüssel und Platzhalter); nichts fällt still auf Englisch zurück. */
class StringsTest {
    /** Texte liegen in :app und (Ampel-Wörter für die Uhr) in :shared; beide werden geprüft. */
    private val app = File("src/main/res")
    private val resDirs = listOf(app, File("../shared/src/main/res"))

    /** Schlüssel → Platzhalter je Text (bei plurals je Menge zusammengefasst), über alle Modul-Verzeichnisse. */
    private fun read(dir: String, roots: List<File> = resDirs): Map<String, Set<String>> {
        val out = sortedMapOf<String, Set<String>>()
        for (root in roots) readInto(File(root, "$dir/strings.xml"), out)
        return out
    }

    private fun readInto(file: File, out: MutableMap<String, Set<String>>) {
        assertTrue("fehlt: $file", file.isFile)
        val doc = DocumentBuilderFactory.newInstance().newDocumentBuilder().parse(file)
        val placeholder = Regex("%(\\d+\\$)?[sd]")
        fun walk(tag: String, text: (org.w3c.dom.Element) -> String) {
            val nodes = doc.getElementsByTagName(tag)
            for (i in 0 until nodes.length) {
                val e = nodes.item(i) as org.w3c.dom.Element
                if (e.getAttribute("translatable") == "false") continue
                out["$tag:" + e.getAttribute("name")] = placeholder.findAll(text(e)).map { it.value }.toSet()
            }
        }
        walk("string") { it.textContent }
        walk("plurals") { e ->
            val items = e.getElementsByTagName("item")
            (0 until items.length).joinToString(" ") { items.item(it).textContent }
        }
    }

    @Test
    fun germanAndEnglishStringsComplete() {
        val en = read("values")
        val de = read("values-de")
        val appOnly = read("values", listOf(app))
        assertTrue("zu wenige Texte: ${appOnly.size}", appOnly.size > 100)
        assertEquals("nur Englisch", emptySet<String>(), en.keys - de.keys)
        assertEquals("nur Deutsch", emptySet<String>(), de.keys - en.keys)
        val differing = en.keys.filter { en[it] != de[it] }
        assertEquals("andere Platzhalter", emptyList<String>(), differing)
    }

    @Test
    fun noIphoneWordingOnAndroid() {
        for (dir in listOf("values", "values-de")) {
            for (root in resDirs) {
                val text = File(root, "$dir/strings.xml").readText().replace(Regex("<!--.*?-->", RegexOption.DOT_MATCHES_ALL), "")
                for (word in listOf("iPhone", "Face ID", "Secure Enclave", "App Store", "Keychain", "Schlüsselbund")) {
                    assertTrue("${root.path}/$dir enthält „$word“", !text.contains(word))
                }
            }
        }
    }

    /** Texte des Plattform-Updates: jeder Schlüssel in beiden Sprachen, mit den Platzhaltern für „fertig“ und „gesamt“. */
    @Test
    fun platformUpdateStringsInBothLanguages() {
        val keys = mapOf(
            "string:platform_update_headline" to emptySet(),
            "string:platform_update_headline_total" to setOf("%1\$d", "%2\$d"),
            "string:platform_update_spoken_total" to setOf("%1\$d", "%2\$d"),
            "string:platform_update_row" to emptySet(),
            "string:platform_update_row_total" to setOf("%1\$d", "%2\$d"),
            "string:platform_update_card_title" to emptySet(),
            "string:platform_update_card_progress" to setOf("%1\$d", "%2\$d"),
        )
        for (dir in listOf("values", "values-de")) {
            val strings = read(dir)
            for ((key, placeholders) in keys) assertEquals("$dir: $key", placeholders, strings[key])
        }
    }
}
