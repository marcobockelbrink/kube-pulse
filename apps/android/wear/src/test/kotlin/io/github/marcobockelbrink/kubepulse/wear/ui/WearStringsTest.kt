package io.github.marcobockelbrink.kubepulse.wear.ui

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.w3c.dom.Element
import java.io.File
import javax.xml.parsers.DocumentBuilderFactory

/** Deutsch und Englisch haben dieselben Texte und Platzhalter (wie `StringsTest` in :app; :shared prüft der dort). */
class WearStringsTest {
    private fun file(dir: String) = File("src/main/res/$dir/strings.xml")

    private fun read(dir: String): Map<String, Set<String>> {
        val root = DocumentBuilderFactory.newInstance().newDocumentBuilder().parse(file(dir)).documentElement
        return (0 until root.childNodes.length).map { root.childNodes.item(it) }.filterIsInstance<Element>()
            .filter { it.getAttribute("translatable") != "false" }
            .associate { e -> "${e.tagName}:${e.getAttribute("name")}" to Regex("%(\\d+\\$)?[sd]").findAll(e.textContent).map { it.value }.toSet() }
    }

    @Test
    fun germanAndEnglishStringsComplete() {
        val en = read("values")
        assertTrue("zu wenige Texte: ${en.size}", en.size > 10)
        assertEquals(en, read("values-de"))
        assertEquals(setOf("%1\$s", "%2\$s"), en["string:watch_faults_seen"])
    }

    @Test
    fun noIphoneWordingOnAndroid() {
        for (dir in listOf("values", "values-de")) {
            val text = file(dir).readText().replace(Regex("<!--.*?-->", RegexOption.DOT_MATCHES_ALL), "")
            for (word in listOf("iPhone", "Apple", "App Store", "Keychain", "Schlüsselbund")) assertFalse("$dir enthält „$word“", text.contains(word))
        }
    }
}
