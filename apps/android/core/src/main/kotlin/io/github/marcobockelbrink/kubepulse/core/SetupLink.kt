package io.github.marcobockelbrink.kubepulse.core

import java.io.ByteArrayInputStream
import java.net.URI
import java.nio.ByteBuffer
import java.nio.charset.CharacterCodingException
import java.nio.charset.CodingErrorAction
import java.security.MessageDigest
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.util.Base64
import java.util.UUID

/** Fehler beim Lesen eines Einrichtungs-Links; [keyword] wie in Go und Swift. */
class SetupLinkException(val keyword: String, val detail: String) :
    Exception("setuplink: $keyword: $detail")

/**
 * Wie die App beim Agenten zugreift (wie iOS `ClusterAccess`).
 *
 * - [Oidc]: Anmeldung beim Aussteller [Oidc.issuer] mit [Oidc.clientId]; Tokens je Aussteller.
 * - [Invite]: per Einladung; mTLS mit dem eigenen Gerätezertifikat, nie ein Token, nie eine Anmeldung.
 */
sealed interface Access {
    data class Oidc(val issuer: URI, val clientId: String) : Access

    /**
     * [person] stammt aus der Antwort des Agenten (der Link-Wert `as` ist nur Anzeige vor dem Einlösen);
     * [deviceId] sind 32 Hex-Zeichen (vor dem Einlösen leer). Nie vollständig anzeigen oder protokollieren.
     */
    data class Invite(val person: String, val deviceId: String) : Access {
        override fun toString(): String = "Invite(person=$person, deviceId=<redacted>)"
    }
}

/** Ein eingerichteter Cluster, wie ihn der Einrichtungs-Link beschreibt. */
data class ClusterConfig(
    val id: UUID,
    val name: String,
    val addr: String,
    val enrollAddr: String,
    val access: Access,
    val serverCaDer: ByteArray,
    /** Name aus dem Einrichtungs-Link; bleibt auch nach dem Umbenennen erhalten („Originalname wiederherstellen“). */
    val originalName: String = name,
) {
    /** OIDC-Cluster (v1/v2-Link), wie bisher. */
    constructor(
        id: UUID,
        name: String,
        addr: String,
        enrollAddr: String,
        issuer: URI,
        clientId: String,
        serverCaDer: ByteArray,
    ) : this(id, name, addr, enrollAddr, Access.Oidc(issuer, clientId), serverCaDer)

    /** OIDC-Zugang oder `null` (Einladung). */
    val oidc: Access.Oidc? get() = access as? Access.Oidc

    /** Einladungs-Zugang oder `null` (OIDC). */
    val invite: Access.Invite? get() = access as? Access.Invite

    val isInvite: Boolean get() = access is Access.Invite

    /**
     * Aussteller eines OIDC-Clusters. Ein eingeladener Cluster hat keinen: dann [IllegalStateException]
     * (nie still mit einem Ersatzwert weiter zum Anmeldedienst). Aufrufer, die beide Arten sehen, nehmen [oidc].
     */
    val issuer: URI get() = oidc?.issuer ?: throw IllegalStateException("invited cluster has no issuer")

    /** Client-ID eines OIDC-Clusters; wie [issuer]. */
    val clientId: String get() = oidc?.clientId ?: throw IllegalStateException("invited cluster has no client id")

    override fun equals(other: Any?): Boolean =
        other is ClusterConfig && id == other.id && name == other.name && addr == other.addr &&
            enrollAddr == other.enrollAddr && access == other.access && serverCaDer.contentEquals(other.serverCaDer) &&
            originalName == other.originalName

    override fun hashCode(): Int {
        var h = id.hashCode()
        h = 31 * h + name.hashCode()
        h = 31 * h + addr.hashCode()
        h = 31 * h + enrollAddr.hashCode()
        h = 31 * h + access.hashCode()
        h = 31 * h + originalName.hashCode()
        return 31 * h + serverCaDer.contentHashCode()
    }

    override fun toString(): String = "ClusterConfig(id=$id, name=$name, addr=$addr, enroll=$enrollAddr, access=$access)"
}

/**
 * Ergebnis von [SetupLink.parse]: Name, Adressen und SHA-256 der Server-CA; bei v1/v2 die Konfiguration
 * [config] (bei v2 ist `config.serverCaDer` noch leer, die App holt die CA bei der Einrichtung und prüft sie
 * gegen [caSha256]); bei v3 nur die Einladung [invite] und **keine** Konfiguration (kein Aussteller).
 */
class ParsedSetupLink(
    val name: String,
    val addr: String,
    val enrollAddr: String,
    val config: ClusterConfig?,
    val caSha256: ByteArray,
    val invite: Invite? = null,
) {
    override fun toString(): String = "ParsedSetupLink(name=$name, addr=$addr, invite=$invite)"
}

/**
 * Einladung aus einem v3-Link: [person] nur zur Anzeige, [id] der Name des Einladungs-Objekts,
 * [code] die 32 geheimen Bytes (nie anzeigen oder protokollieren).
 */
class Invite(val person: String, val id: String, val code: ByteArray) {
    override fun equals(other: Any?): Boolean =
        other is Invite && person == other.person && id == other.id && code.contentEquals(other.code)

    override fun hashCode(): Int = 31 * (31 * person.hashCode() + id.hashCode()) + code.contentHashCode()

    /** Ohne den Code, damit er nicht in Logs oder Debug-Ausgaben landet. */
    override fun toString(): String = "Invite(person=$person, id=$id, code=<redacted>)"
}

/**
 * Einrichtungs-Link `kubepulse://add?...`, Format v1 (CA eingebettet, `ca=`) oder v2 (nur SHA-256
 * der CA, `caf=`) oder v3 (Einladung: `as=`, `inv=<id>.<code>`, kein Aussteller, kein Client). Regeln und Testfälle sind dieselben wie in
 * `internal/setuplink` (Go), `SetupLink.swift` (iOS) und `testdata/setuplink/cases.json`.
 * Ein Link gilt nur, wenn er Byte für Byte dem entspricht, was der Neuaufbau aus dem
 * gelesenen Inhalt ergäbe (kanonische Form).
 */
object SetupLink {
    private const val PREFIX = "kubepulse://add?"
    private const val MAX_LINK = 4096
    private const val MAX_NAME = 64
    private const val MAX_CLIENT = 128
    private const val MAX_HOST = 253
    private val PARAM_ORDER_V1 = listOf("v", "name", "addr", "enroll", "issuer", "client", "ca")
    private val PARAM_ORDER_V2 = listOf("v", "name", "addr", "enroll", "issuer", "client", "caf")
    private val PARAM_ORDER_V3 = listOf("v", "name", "as", "addr", "enroll", "caf", "inv")
    private const val MAX_PERSON = 40
    private const val CODE_BYTES = 32
    private const val CODE_CHARS = 43
    private const val SHA256_BYTES = 32

    /**
     * Bekannte Parameter je Version. Solange `v` noch nicht gelesen ist, sind die beider Versionen
     * erlaubt; eine Mischung fällt dann beim Kanon-Vergleich auf (wie Go).
     */
    private fun known(k: String, version: String?): Boolean = when (version) {
        "1" -> k in PARAM_ORDER_V1
        "2" -> k in PARAM_ORDER_V2
        "3" -> k in PARAM_ORDER_V3
        else -> k in PARAM_ORDER_V1 || k == "caf" || k == "as" || k == "inv"
    }

    private class Fail(val msg: String) : Exception(msg)

    private fun fail(kw: String, detail: String) = SetupLinkException(kw, detail)

    fun parse(link: String, id: UUID = UUID.randomUUID()): ParsedSetupLink {
        val size = link.toByteArray(Charsets.UTF_8).size
        if (size > MAX_LINK) throw fail("length", "link is $size bytes, limit $MAX_LINK")
        if (!link.startsWith(PREFIX)) throw fail("param", "link must start with $PREFIX")
        val raw = link.substring(PREFIX.length)
        if ('+' in raw) throw fail("param", "raw '+' not allowed, use %20")
        if ('#' in raw || '?' in raw) throw fail("param", "unexpected '#' or '?'")

        val vals = HashMap<String, String>()
        for ((i, seg) in raw.split('&').withIndex()) {
            val eq = seg.indexOf('=')
            if (eq <= 0) throw fail("param", "malformed parameter")
            val k = seg.substring(0, eq)
            if (i == 0) {
                // Die Version kommt zuerst und wird vor allem anderen geprüft (wie Go).
                if (k != "v") throw fail("v", "the first parameter must be v")
                if (seg.substring(eq + 1) !in listOf("1", "2", "3")) throw fail("version", "unsupported version")
            }
            if (!known(k, vals["v"])) throw fail("param", "unknown parameter $k")
            if (k in vals) throw fail("param", "duplicate parameter $k")
            vals[k] = percentDecode(seg.substring(eq + 1))
                ?: throw fail("param", "parameter $k not valid percent-encoding")
        }
        var invite: Invite? = null
        val der: ByteArray
        val caf: ByteArray
        val cert: X509Certificate?
        when (vals["v"]) {
            "1" -> {
                val d = base64UrlDecode(vals["ca"] ?: "")
                if (d == null || d.isEmpty()) throw fail("ca", "not base64url without padding")
                cert = parseCertificate(d) ?: throw fail("ca", "not an X.509 certificate")
                der = d
                caf = MessageDigest.getInstance("SHA-256").digest(d)
            }
            "2", "3" -> {
                val sum = base64UrlDecode(vals["caf"] ?: "")
                if (sum == null || sum.size != SHA256_BYTES) throw fail("caf", "not $SHA256_BYTES bytes of base64url without padding")
                cert = null
                der = ByteArray(0)
                caf = sum
                if (vals["v"] == "3") invite = parseInvite(vals)
            }
            else -> throw fail("v", "unsupported version")
        }

        val name = vals["name"] ?: ""
        val addr = vals["addr"] ?: ""
        val enroll = vals["enroll"] ?: ""
        val issuer = vals["issuer"] ?: ""
        val client = vals["client"] ?: ""
        if (invite != null) validateInvite(name, addr, enroll, invite) else validate(name, addr, enroll, issuer, client, cert)
        // Ein Fingerabdruck aus lauter Nullen ist kein Fingerabdruck (wie Go).
        if (cert == null && caf.all { it == 0.toByte() }) throw fail("caf", "missing CA fingerprint")

        if (build(name, addr, enroll, issuer, client, der, caf, invite) != link) {
            throw fail("param", "link is not canonical")
        }
        // v3: keine Konfiguration (kein Aussteller, auch kein Platzhalter); die App baut die vorläufige selbst.
        if (invite != null) return ParsedSetupLink(name, addr, enroll, null, caf, invite)
        val issuerUri = try {
            URI(issuer)
        } catch (e: java.net.URISyntaxException) {
            throw fail("issuer", "not valid https URL")
        }
        return ParsedSetupLink(name, addr, enroll, ClusterConfig(id, name, addr, enroll, issuerUri, client, der), caf, null)
    }

    private fun parseInvite(vals: Map<String, String>): Invite {
        val inv = vals["inv"] ?: ""
        val dot = inv.indexOf('.')
        if (dot < 0) throw fail("inv", "must be <id>.<code>")
        val code = inv.substring(dot + 1)
        val raw = if (code.length == CODE_CHARS) base64UrlDecode(code) else null
        if (raw == null || raw.size != CODE_BYTES) throw fail("inv", "code is not $CODE_BYTES bytes of base64url without padding")
        return Invite(vals["as"] ?: "", inv.substring(0, dot), raw)
    }

    /** v3: Name, Adressen, Person und Einladungs-ID; kein Aussteller, kein Client, keine CA. */
    private fun validateInvite(name: String, addr: String, enroll: String, invite: Invite) {
        validateName(name)
        try { validHostPort(addr) } catch (e: Fail) { throw fail("addr", e.msg) }
        try { validHostPort(enroll) } catch (e: Fail) { throw fail("enroll", e.msg) }
        if (!validLabel(invite.person, MAX_PERSON)) {
            throw fail("as", "must match ^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$ (1-$MAX_PERSON characters)")
        }
        if (!validLabel(invite.id, 63)) throw fail("inv", "id must be a DNS label (a-z 0-9 -, 1-63 characters)")
    }

    /** ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ mit höchstens [max] Zeichen. */
    private fun validLabel(s: String, max: Int): Boolean =
        s.isNotEmpty() && s.length <= max && s.first() != '-' && s.last() != '-' &&
            s.all { it in 'a'..'z' || it in '0'..'9' || it == '-' }

    // region Kanonische Form

    /** v3, wenn [invite] gesetzt ist; v1, wenn [der] die CA enthält, sonst v2 mit dem Fingerabdruck [caf]. */
    private fun build(name: String, addr: String, enroll: String, issuer: String, client: String, der: ByteArray, caf: ByteArray, invite: Invite?): String {
        if (invite != null) {
            val vals3 = listOf("3", name, invite.person, addr, enroll, base64UrlEncode(caf), invite.id + "." + base64UrlEncode(invite.code))
            return PREFIX + PARAM_ORDER_V3.zip(vals3).joinToString("&") { (k, v) -> "$k=${escape(v)}" }
        }
        val v1 = der.isNotEmpty()
        val vals = listOf(if (v1) "1" else "2", name, addr, enroll, issuer, client, base64UrlEncode(if (v1) der else caf))
        return PREFIX + (if (v1) PARAM_ORDER_V1 else PARAM_ORDER_V2).zip(vals).joinToString("&") { (k, v) -> "$k=${escape(v)}" }
    }

    private fun isUnreserved(b: Int) =
        b in 0x41..0x5A || b in 0x61..0x7A || b in 0x30..0x39 || b == '-'.code || b == '_'.code || b == '.'.code || b == '~'.code

    private fun escape(s: String): String {
        val sb = StringBuilder()
        for (b in s.toByteArray(Charsets.UTF_8)) {
            val v = b.toInt() and 0xFF
            if (isUnreserved(v)) sb.append(v.toChar()) else sb.append('%').append("%02X".format(v))
        }
        return sb.toString()
    }

    private fun hexVal(c: Char): Int = when (c) {
        in '0'..'9' -> c - '0'
        in 'A'..'F' -> c - 'A' + 10
        in 'a'..'f' -> c - 'a' + 10
        else -> -1
    }

    /** Wie Go QueryUnescape (ohne '+'-Sonderfall; ein rohes '+' ist vorher abgelehnt), streng UTF-8. */
    private fun percentDecode(s: String): String? {
        val out = java.io.ByteArrayOutputStream()
        var i = 0
        while (i < s.length) {
            val c = s[i]
            if (c == '%') {
                if (i + 2 >= s.length) return null
                val h = hexVal(s[i + 1])
                val l = hexVal(s[i + 2])
                if (h < 0 || l < 0) return null
                out.write(h shl 4 or l)
                i += 3
            } else {
                val cp = s.codePointAt(i)
                val n = Character.charCount(cp)
                out.write(s.substring(i, i + n).toByteArray(Charsets.UTF_8))
                i += n
            }
        }
        return try {
            Charsets.UTF_8.newDecoder()
                .onMalformedInput(CodingErrorAction.REPORT)
                .onUnmappableCharacter(CodingErrorAction.REPORT)
                .decode(ByteBuffer.wrap(out.toByteArray()))
                .toString()
        } catch (e: CharacterCodingException) {
            null
        }
    }

    // endregion

    // region base64url (ohne Padding; wie Go werden \r und \n ignoriert, der Kanon-Vergleich fängt sie ab)

    private fun base64UrlEncode(d: ByteArray): String =
        Base64.getUrlEncoder().withoutPadding().encodeToString(d)

    private const val B64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

    private fun base64UrlDecode(s: String): ByteArray? {
        val vals = ArrayList<Int>(s.length)
        for (c in s) {
            if (c == '\n' || c == '\r') continue
            val idx = B64.indexOf(c)
            if (idx < 0) return null
            vals.add(idx)
        }
        if (vals.size % 4 == 1) return null
        val out = java.io.ByteArrayOutputStream()
        var i = 0
        while (i + 4 <= vals.size) {
            val n = vals[i] shl 18 or (vals[i + 1] shl 12) or (vals[i + 2] shl 6) or vals[i + 3]
            out.write(n shr 16 and 255); out.write(n shr 8 and 255); out.write(n and 255)
            i += 4
        }
        when (vals.size - i) {
            2 -> out.write((vals[i] shl 18 or (vals[i + 1] shl 12)) shr 16 and 255)
            3 -> {
                val n = vals[i] shl 18 or (vals[i + 1] shl 12) or (vals[i + 2] shl 6)
                out.write(n shr 16 and 255); out.write(n shr 8 and 255)
            }
        }
        return out.toByteArray()
    }

    /** Genau ein DER-Zertifikat, nichts dahinter (wie Go ParseCertificate). */
    private fun parseCertificate(der: ByteArray): X509Certificate? = try {
        val cert = CertificateFactory.getInstance("X.509")
            .generateCertificate(ByteArrayInputStream(der)) as? X509Certificate
        if (cert != null && cert.encoded.contentEquals(der)) cert else null
    } catch (e: Exception) {
        // Das JDK wirft bei kaputtem DER nicht nur CertificateException; Errors bleiben unberührt.
        null
    }

    // endregion

    // region Prüfungen

    private fun validate(name: String, addr: String, enroll: String, issuer: String, client: String, cert: X509Certificate?) {
        validateName(name)
        try { validHostPort(addr) } catch (e: Fail) { throw fail("addr", e.msg) }
        try { validHostPort(enroll) } catch (e: Fail) { throw fail("enroll", e.msg) }
        try { validIssuer(issuer) } catch (e: Fail) { throw fail("issuer", e.msg) }
        validateClientAndCa(client, cert)
    }

    private fun validateName(name: String) {
        val cps = name.codePoints().toArray()
        if (cps.size < 1 || cps.size > MAX_NAME) throw fail("name", "must be 1-$MAX_NAME characters")
        var visible = false
        for (cp in cps) {
            when (Character.getType(cp).toByte()) {
                Character.CONTROL, Character.FORMAT, Character.LINE_SEPARATOR, Character.PARAGRAPH_SEPARATOR ->
                    throw fail("name", "must not contain control, format or line-separator characters")
            }
            if (!Character.isSpaceChar(cp) && !Character.isWhitespace(cp)) visible = true
        }
        if (!visible) throw fail("name", "must contain a non-space character")
    }

    private fun validateClientAndCa(client: String, cert: X509Certificate?) {
        val clientBytes = client.toByteArray(Charsets.UTF_8)
        if (clientBytes.size < 1 || clientBytes.size > MAX_CLIENT) throw fail("client", "must be 1-$MAX_CLIENT characters")
        for (b in clientBytes) {
            val v = b.toInt() and 0xFF
            if (!(isUnreserved(v) && v != '~'.code)) throw fail("client", "allowed characters are A-Z a-z 0-9 . _ -")
        }

        // getBasicConstraints() ist -1 ohne die Erweiterung oder ohne CA:true (wie Go).
        // v2: die CA kommt erst bei der Einrichtung (ServerCaPick prüft dort CA:true).
        if (cert == null) return
        if (cert.basicConstraints < 0) throw fail("ca", "certificate is not CA (BasicConstraints CA:true)")
    }

    private fun validPort(p: String) {
        if (p.isEmpty() || p.length > 5 || p.any { it !in '0'..'9' } || (p.length > 1 && p[0] == '0')) {
            throw Fail("invalid port")
        }
        val n = p.toInt()
        if (n < 1 || n > 65535) throw Fail("port must be 1-65535")
    }

    /** Wie Go net.SplitHostPort plus Prüfungen. */
    private fun validHostPort(s: String) {
        val host: String
        val port: String
        if (s.startsWith("[")) {
            val close = s.indexOf(']')
            if (close < 0 || close + 1 >= s.length || s[close + 1] != ':') throw Fail("must be host:port")
            host = s.substring(1, close)
            port = s.substring(close + 2)
        } else {
            val colon = s.lastIndexOf(':')
            if (colon < 0) throw Fail("must be host:port")
            host = s.substring(0, colon)
            port = s.substring(colon + 1)
            if (':' in host) throw Fail("must be host:port")
        }
        if ('[' in host || ']' in host) throw Fail("must be host:port")
        validPort(port)
        validHost(host, s.startsWith("["))
    }

    private fun validHost(host: String, bracketed: Boolean) {
        val ipChars = host.isNotEmpty() && host.all { hexVal(it) >= 0 || it == ':' || it == '.' }
        val v4 = if (ipChars) parseIPv4(host) else null
        val v6 = if (ipChars) parseIPv6(host) else null
        if (v4 != null || v6 != null) {
            var mapped = false
            if (v6 != null) {
                mapped = (0 until 10).all { v6[it] == 0.toByte() } && v6[10] == 0xFF.toByte() && v6[11] == 0xFF.toByte()
            }
            if (bracketed != (v6 != null) || mapped) throw Fail("IPv6 literals need brackets, IPv4 must not have them")
            return
        }
        if (bracketed) throw Fail("brackets are only for IPv6 literals")
        validDns(host)
    }

    private fun parseIPv4(s: String): ByteArray? {
        val parts = s.split('.')
        if (parts.size != 4) return null
        val out = ByteArray(4)
        for ((i, p) in parts.withIndex()) {
            if (p.isEmpty() || p.length > 3 || p.any { it !in '0'..'9' } || (p.length > 1 && p[0] == '0')) return null
            val n = p.toInt()
            if (n > 255) return null
            out[i] = n.toByte()
        }
        return out
    }

    /** Streng wie Go netip.ParseAddr, ohne Zonen: ein "::" höchstens einmal, mindestens eine Null-Gruppe. */
    private fun parseIPv6(s: String): ByteArray? {
        if (':' !in s) return null
        val ell = s.indexOf("::")
        if (ell >= 0 && s.lastIndexOf("::") != ell) return null
        val head = if (ell >= 0) s.substring(0, ell) else s
        val tail = if (ell >= 0) s.substring(ell + 2) else ""
        val headBytes = parseGroups(head, last = ell < 0) ?: return null
        val tailBytes = if (ell >= 0) parseGroups(tail, last = true) ?: return null else ByteArray(0)
        val out = ByteArray(16)
        if (ell < 0) {
            if (headBytes.size != 16) return null
            return headBytes
        }
        if (headBytes.size + tailBytes.size > 14) return null
        headBytes.copyInto(out)
        tailBytes.copyInto(out, 16 - tailBytes.size)
        return out
    }

    /** Doppelpunkt-getrennte 16-Bit-Gruppen; ein eingebettetes IPv4 nur als letztes Element. */
    private fun parseGroups(s: String, last: Boolean): ByteArray? {
        if (s.isEmpty()) return ByteArray(0)
        val groups = s.split(':')
        val out = java.io.ByteArrayOutputStream()
        for ((i, g) in groups.withIndex()) {
            if ('.' in g) {
                if (!last || i != groups.size - 1) return null
                out.write(parseIPv4(g) ?: return null)
            } else {
                if (g.isEmpty() || g.length > 4 || g.any { hexVal(it) < 0 }) return null
                val n = g.toInt(16)
                out.write(n shr 8); out.write(n and 255)
            }
        }
        return out.toByteArray()
    }

    private fun validDns(h: String) {
        if (h.isEmpty() || h.length > MAX_HOST) throw Fail("invalid host")
        val labels = h.split('.')
        for (lb in labels) {
            if (lb.isEmpty() || lb.length > 63 || lb.first() == '-' || lb.last() == '-') throw Fail("invalid host label")
            for (c in lb) {
                if (!(c in 'a'..'z' || c in 'A'..'Z' || c in '0'..'9' || c == '-')) throw Fail("invalid host character")
            }
        }
        if (labels.last().all { it in '0'..'9' }) throw Fail("host must not end in numeric label")
    }

    private fun validIssuer(s: String) {
        val https = "https://"
        if (!s.startsWith(https) || '?' in s || '#' in s) throw Fail("must be an https URL without query or fragment")
        val rest = s.substring(https.length)
        val slash = rest.indexOf('/')
        if (slash >= 0) {
            for (c in rest.substring(slash)) {
                if (!(c == '/' || (c.code < 128 && isUnreserved(c.code)))) {
                    throw Fail("path may only contain A-Z a-z 0-9 . _ ~ - and /")
                }
            }
        }
        val authority = if (slash >= 0) rest.substring(0, slash) else rest
        if (authority.isEmpty() || '@' in authority || authority.endsWith(":")) throw Fail("not valid https URL")
        val host: String
        var port: String? = null
        val bracketed = authority.startsWith("[")
        if (bracketed) {
            val close = authority.indexOf(']')
            if (close < 0) throw Fail("not valid https URL")
            host = authority.substring(1, close)
            val tail = authority.substring(close + 1)
            if (tail.isNotEmpty()) {
                if (tail[0] != ':') throw Fail("not valid https URL")
                port = tail.substring(1)
            }
        } else {
            val colon = authority.lastIndexOf(':')
            if (colon >= 0) {
                host = authority.substring(0, colon)
                port = authority.substring(colon + 1)
                if (':' in host) throw Fail("not valid https URL")
            } else {
                host = authority
            }
        }
        if (port != null) validPort(port)
        validHost(host, bracketed)
    }

    // endregion
}
