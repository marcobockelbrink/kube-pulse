package io.github.marcobockelbrink.kubepulse.wear

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.w3c.dom.Element
import java.io.File
import javax.xml.parsers.DocumentBuilderFactory

/** Was sonst erst in Google Play oder an der Uhr auffiele. */
class ManifestTest {
    private val ns = "http://schemas.android.com/apk/res/android"
    private fun parse(path: String) = DocumentBuilderFactory.newInstance().apply { isNamespaceAware = true }.newDocumentBuilder().parse(File(path)).documentElement
    private fun Element.all(tag: String) = getElementsByTagName(tag).let { l -> (0 until l.length).map { l.item(it) as Element } }
    private fun Element.a(name: String) = getAttributeNS(ns, name)
    private val manifest = parse("src/main/AndroidManifest.xml")

    @Test
    fun watchOnlyAndNotStandalone() {
        assertEquals(listOf("android.hardware.type.watch" to ""), manifest.all("uses-feature").map { it.a("name") to it.a("required") })
        assertEquals(listOf("com.google.android.wearable.standalone" to "false"), manifest.all("meta-data").filter { (it.parentNode as Element).tagName == "application" }.map { it.a("name") to it.a("value") })
        assertEquals("false", manifest.all("application").single().a("allowBackup"))
    }

    @Test
    fun listenerOnlyHearsTheState() {
        assertEquals(listOf(".PhoneListener", ".face.StatusComplicationService"), manifest.all("service").map { it.a("name") })
        val service = manifest.all("service").first()
        assertEquals(listOf("com.google.android.gms.wearable.DATA_CHANGED"), service.all("action").map { it.a("name") })
        assertEquals(listOf(Triple("wear", "*", "/kp/state")), service.all("data").map { Triple(it.a("scheme"), it.a("host"), it.a("path")) })
    }

    @Test
    fun noCleartextAndOnlySystemCas() {
        assertEquals("@xml/network_security_config", manifest.all("application").single().a("networkSecurityConfig"))
        val config = parse("src/main/res/xml/network_security_config.xml")
        assertEquals(emptyList<Element>(), config.all("domain-config") + config.all("debug-overrides"))
        assertEquals("false", config.all("base-config").single().getAttribute("cleartextTrafficPermitted"))
        assertEquals(listOf("system"), config.all("certificates").map { it.getAttribute("src") })
    }

    /** Ohne die Fähigkeit findet das Handy die Uhr nicht. Der Release-Build beachtet `keep` nur unter `res/raw`. */
    @Test
    fun capabilitySurvivesTheReleaseBuild() {
        assertEquals(listOf("kube_pulse_watch"), parse("src/main/res/values/wear.xml").all("item").map { it.textContent })
        val keep = File("src/main/res/raw/keep.xml")
        assertTrue("fehlt: $keep", keep.isFile)
        assertEquals("@array/android_wear_capabilities", parse(keep.path).getAttributeNS("http://schemas.android.com/tools", "keep"))
    }
}
