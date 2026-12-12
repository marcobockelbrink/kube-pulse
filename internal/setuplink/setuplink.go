// Package setuplink builds and parses the kubepulse://add link that carries
// everything the mobile app needs to add a cluster. The link holds no secret:
// only addresses, the OIDC issuer and client ID, and the public server CA.
//
// Format v1 (the app implements the same rules; testdata/setuplink/cases.json
// is the shared contract):
//
//	kubepulse://add?v=1&name=<pct>&addr=<host:port>&enroll=<host:port>&issuer=<https-URL>&client=<id>&ca=<base64url(DER)>
//
// Format v2 carries only the SHA-256 of the CA's DER bytes; the app fetches the
// CA from the agent's TLS chain on setup and checks it against this value:
//
//	kubepulse://add?v=2&name=<pct>&addr=<host:port>&enroll=<host:port>&issuer=<https-URL>&client=<id>&caf=<base64url(SHA-256)>
//
// Format v3 is the invitation link. It has no issuer and no client; "as" is the
// invited person (display only), "inv" is <id>.<code>, where id is the
// Invitation's Kubernetes object name (a DNS label) and code is the unpadded
// base64url of exactly 32 bytes:
//
//	kubepulse://add?v=3&name=<pct>&as=<person>&addr=<host:port>&enroll=<host:port>&caf=<base64url(SHA-256)>&inv=<id>.<code>
//
// The person matches ^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$ (1-40 characters).
// The version is checked before any other parameter: v must be the first
// parameter, and an unsupported version fails with keyword version.
//
// Canonical form: a link is accepted only if it is byte-for-byte what Build
// would produce for its decoded content. So: parameters in the order above;
// each value UTF-8, with every byte outside A-Z a-z 0-9 - _ . ~ written as
// uppercase %XX (space is %20, a raw "+", raw space, raw non-ASCII, lowercase
// hex, needless escapes, newlines, and padding are all
// rejected with keyword param; ports have no leading zeros). ca is the unpadded base64url of exactly one DER
// certificate with nothing after it; caf is the unpadded base64url of exactly 32 bytes.
// Errors read "setuplink: <keyword>: <detail>" where keyword is one of
// v, version, name, as, addr, enroll, issuer, client, ca, caf, inv, param, length.
package setuplink

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	scheme     = "kubepulse"
	action     = "add"
	versionCA  = "1" // CA embedded
	versionFP  = "2" // CA fingerprint only
	versionInv = "3" // invitation, CA fingerprint only
	maxLink    = 4096
	maxName    = 64
	maxClient  = 128
	maxHostLen = 253
	maxPerson  = 40
	codeBytes  = 32
	codeChars  = 43 // unpadded base64url of codeBytes
)

// Link is the decoded content of a setup link.
type Link struct {
	Name       string
	Addr       string            // agent gRPC address host:port
	EnrollAddr string            // enrollment address host:port
	Issuer     string            // OIDC issuer, https, no query or fragment
	ClientID   string            // OIDC client ID
	ServerCA   *x509.Certificate // v1 only; nil for v2
	CASHA256   [32]byte          // SHA-256 of the server CA (DER)
	Person     string            // v3 only: invited person
	InviteID   string            // v3 only: invitation ID
	InviteCode []byte            // v3 only: 32-byte invitation code
}

var (
	paramOrderV1 = []string{"v", "name", "addr", "enroll", "issuer", "client", "ca"}
	paramOrderV2 = []string{"v", "name", "addr", "enroll", "issuer", "client", "caf"}
	paramOrderV3 = []string{"v", "name", "as", "addr", "enroll", "caf", "inv"}
)

func fail(kw, format string, a ...any) error {
	return fmt.Errorf("setuplink: %s: %s", kw, fmt.Sprintf(format, a...))
}

// Build validates l and returns its link with deterministic parameter order:
// v3 if any invitation field is set, otherwise v1 with the CA if l.ServerCA is
// set, otherwise v2 with l.CASHA256.
func Build(l Link) (string, error) {
	if err := validate(l); err != nil {
		return "", err
	}
	vals := map[string]string{
		"name": l.Name, "addr": l.Addr, "enroll": l.EnrollAddr,
		"issuer": l.Issuer, "client": l.ClientID,
	}
	order := paramOrderV2
	if isInvitation(l) {
		order = paramOrderV3
		vals["v"] = versionInv
		vals["as"] = l.Person
		vals["caf"] = base64.RawURLEncoding.EncodeToString(l.CASHA256[:])
		vals["inv"] = l.InviteID + "." + base64.RawURLEncoding.EncodeToString(l.InviteCode)
	} else if l.ServerCA != nil {
		order = paramOrderV1
		vals["v"] = versionCA
		vals["ca"] = base64.RawURLEncoding.EncodeToString(l.ServerCA.Raw)
	} else {
		vals["v"] = versionFP
		vals["caf"] = base64.RawURLEncoding.EncodeToString(l.CASHA256[:])
	}
	parts := make([]string, 0, len(order))
	for _, k := range order {
		parts = append(parts, k+"="+escape(vals[k]))
	}
	s := scheme + "://" + action + "?" + strings.Join(parts, "&")
	if len(s) > maxLink {
		return "", fail("length", "link is %d bytes, limit %d", len(s), maxLink)
	}
	return s, nil
}

func isInvitation(l Link) bool {
	return l.Person != "" || l.InviteID != "" || len(l.InviteCode) > 0
}

// escape percent-encodes with %20 for spaces (never "+").
func escape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// Parse decodes and strictly validates a setup link.
func Parse(s string) (Link, error) {
	if len(s) > maxLink {
		return Link{}, fail("length", "link is %d bytes, limit %d", len(s), maxLink)
	}
	prefix := scheme + "://" + action + "?"
	if !strings.HasPrefix(s, prefix) {
		return Link{}, fail("param", "link must start with %s", prefix)
	}
	raw := s[len(prefix):]
	if strings.Contains(raw, "+") {
		return Link{}, fail("param", "raw '+' is not allowed, use %%20")
	}
	if strings.ContainsAny(raw, "#?") {
		return Link{}, fail("param", "unexpected '#' or '?'")
	}
	vals := map[string]string{}
	for i, seg := range strings.Split(raw, "&") {
		k, v, ok := strings.Cut(seg, "=")
		if !ok || k == "" {
			return Link{}, fail("param", "malformed parameter %q", seg)
		}
		if i == 0 {
			// The version comes first and is checked before anything else, so a
			// future version with new parameters is reported as such.
			if k != "v" {
				return Link{}, fail("v", "the first parameter must be v")
			}
			if v != versionCA && v != versionFP && v != versionInv {
				return Link{}, fail("version", "unsupported version %q", v)
			}
		}
		if !knownParam(k, vals["v"]) {
			return Link{}, fail("param", "unknown parameter %q", k)
		}
		if _, dup := vals[k]; dup {
			return Link{}, fail("param", "duplicate parameter %q", k)
		}
		dec, err := url.QueryUnescape(v)
		if err != nil || !utf8.ValidString(dec) {
			return Link{}, fail("param", "parameter %q is not valid percent-encoding", k)
		}
		vals[k] = dec
	}
	l := Link{Name: vals["name"], Addr: vals["addr"], EnrollAddr: vals["enroll"], Issuer: vals["issuer"], ClientID: vals["client"]}
	switch vals["v"] {
	case versionInv:
		sum, err := base64.RawURLEncoding.DecodeString(vals["caf"])
		if err != nil || len(sum) != sha256.Size {
			return Link{}, fail("caf", "not %d bytes of base64url without padding", sha256.Size)
		}
		copy(l.CASHA256[:], sum)
		l.Person = vals["as"]
		id, code, ok := strings.Cut(vals["inv"], ".")
		if !ok {
			return Link{}, fail("inv", "must be <id>.<code>")
		}
		raw, err := base64.RawURLEncoding.DecodeString(code)
		if err != nil || len(code) != codeChars || len(raw) != codeBytes {
			return Link{}, fail("inv", "code is not %d bytes of base64url without padding", codeBytes)
		}
		l.InviteID, l.InviteCode = id, raw
	case versionCA:
		der, err := base64.RawURLEncoding.DecodeString(vals["ca"])
		if err != nil || len(der) == 0 {
			return Link{}, fail("ca", "not base64url without padding")
		}
		if l.ServerCA, err = x509.ParseCertificate(der); err != nil {
			return Link{}, fail("ca", "not an X.509 certificate")
		}
		l.CASHA256 = sha256.Sum256(der)
	case versionFP:
		sum, err := base64.RawURLEncoding.DecodeString(vals["caf"])
		if err != nil || len(sum) != sha256.Size {
			return Link{}, fail("caf", "not %d bytes of base64url without padding", sha256.Size)
		}
		copy(l.CASHA256[:], sum)
	default:
		return Link{}, fail("v", "unsupported version %q", vals["v"])
	}
	if err := validate(l); err != nil {
		return Link{}, err
	}
	if canon, err := Build(l); err != nil || canon != s {
		return Link{}, fail("param", "link is not canonical")
	}
	return l, nil
}

// knownParam checks k against the version's parameters. The version may not
// be known yet (v comes first in canonical links); then any parameter of
// either version passes here and the canonical check rejects the mix.
func knownParam(k, version string) bool {
	order := append(append([]string{}, paramOrderV1...), "caf", "as", "inv")
	switch version {
	case versionInv:
		order = paramOrderV3
	case versionCA:
		order = paramOrderV1
	case versionFP:
		order = paramOrderV2
	}
	for _, p := range order {
		if p == k {
			return true
		}
	}
	return false
}

func validate(l Link) error {
	if isInvitation(l) {
		return validateInvitation(l)
	}
	if err := validateCommon(l); err != nil {
		return err
	}
	return validateOIDC(l)
}

// validateInvitation checks a v3 link: no issuer, client or embedded CA.
func validateInvitation(l Link) error {
	if l.Issuer != "" || l.ClientID != "" || l.ServerCA != nil {
		return fail("param", "an invitation link has no issuer, client or CA")
	}
	if err := validateCommon(l); err != nil {
		return err
	}
	if !validPerson(l.Person) {
		return fail("as", "must match ^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$ (1-%d characters)", maxPerson)
	}
	if !validDNSLabel(l.InviteID) {
		return fail("inv", "id must be a DNS label (a-z 0-9 -, 1-63 characters)")
	}
	if len(l.InviteCode) != codeBytes {
		return fail("inv", "code must be %d bytes", codeBytes)
	}
	if l.CASHA256 == ([sha256.Size]byte{}) {
		return fail("caf", "missing CA fingerprint")
	}
	return nil
}

func validPerson(s string) bool {
	return len(s) <= maxPerson && validLabel(s)
}

func validDNSLabel(s string) bool {
	return len(s) <= 63 && validLabel(s)
}

// validLabel matches ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ (length is the caller's).
func validLabel(s string) bool {
	if s == "" || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// validateCommon checks the fields every version carries.
func validateCommon(l Link) error {
	if !utf8.ValidString(l.Name) {
		return fail("name", "must be valid UTF-8")
	}
	if n := utf8.RuneCountInString(l.Name); n < 1 || n > maxName {
		return fail("name", "must be 1-%d characters", maxName)
	}
	visible := false
	for _, r := range l.Name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return fail("name", "must not contain control, format or line-separator characters")
		}
		if !unicode.IsSpace(r) {
			visible = true
		}
	}
	if !visible {
		return fail("name", "must contain a non-space character")
	}
	if err := validHostPort(l.Addr); err != nil {
		return fail("addr", "%v", err)
	}
	if err := validHostPort(l.EnrollAddr); err != nil {
		return fail("enroll", "%v", err)
	}
	return nil
}

// validateOIDC checks issuer, client and CA of v1 and v2 links.
func validateOIDC(l Link) error {
	if err := validIssuer(l.Issuer); err != nil {
		return fail("issuer", "%v", err)
	}
	if n := len(l.ClientID); n < 1 || n > maxClient {
		return fail("client", "must be 1-%d characters", maxClient)
	}
	for _, r := range l.ClientID {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return fail("client", "allowed characters are A-Z a-z 0-9 . _ -")
		}
	}
	if l.ServerCA == nil {
		if l.CASHA256 == ([sha256.Size]byte{}) {
			return fail("caf", "missing CA fingerprint")
		}
		return nil
	}
	if !l.ServerCA.BasicConstraintsValid || !l.ServerCA.IsCA {
		return fail("ca", "certificate is not a CA (BasicConstraints CA:true)")
	}
	return nil
}

func validIssuer(s string) error {
	if !strings.HasPrefix(s, "https://") || strings.ContainsAny(s, "?#") {
		return fmt.Errorf("must be an https URL without query or fragment")
	}
	// Pfad nur aus RFC-3986-Unreserved-Zeichen und "/" (kein Escaping, keine
	// Leer-, Steuer- oder Nicht-ASCII-Zeichen).
	if i := strings.IndexByte(s[len("https://"):], '/'); i >= 0 {
		for _, r := range s[len("https://")+i:] {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._~-", r)) {
				return fmt.Errorf("path may only contain A-Z a-z 0-9 . _ ~ - and /")
			}
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("not a valid https URL")
	}
	if p := u.Port(); p != "" {
		if err := validPort(p); err != nil {
			return err
		}
	}
	return validHost(u.Hostname(), strings.HasPrefix(u.Host, "["))
}

func validPort(port string) error {
	if port == "" || len(port) > 5 || strings.Trim(port, "0123456789") != "" || (len(port) > 1 && port[0] == '0') {
		return fmt.Errorf("invalid port")
	}
	if p, _ := strconv.Atoi(port); p < 1 || p > 65535 {
		return fmt.Errorf("port must be 1-65535")
	}
	return nil
}

func validHostPort(s string) error {
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return fmt.Errorf("must be host:port")
	}
	if err := validPort(port); err != nil {
		return err
	}
	return validHost(host, strings.HasPrefix(s, "["))
}

func validHost(host string, bracketed bool) error {
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || bracketed != ip.Is6() || ip.Is4In6() {
			return fmt.Errorf("IPv6 literals need brackets, IPv4 must not have them")
		}
		return nil
	}
	if bracketed {
		return fmt.Errorf("brackets are only for IPv6 literals")
	}
	return validDNS(host)
}

func validDNS(h string) error {
	if h == "" || len(h) > maxHostLen {
		return fmt.Errorf("invalid host")
	}
	labels := strings.Split(h, ".")
	for _, lb := range labels {
		if lb == "" || len(lb) > 63 || lb[0] == '-' || lb[len(lb)-1] == '-' {
			return fmt.Errorf("invalid host label")
		}
		for _, r := range lb {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return fmt.Errorf("invalid host character")
			}
		}
	}
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return fmt.Errorf("host must not end in a numeric label")
	}
	return nil
}
