package pushproto

import (
	"bytes"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "schreibt testdata/push/vectors.json neu")

const vectorsPath = "../../testdata/push/vectors.json"

const vectorTimestamp = 1765300000

// vectors ist das Format der Testvektor-Datei; die Swift-Tests lesen dieselbe.
type vectors struct {
	PushKey      string `json:"push_key"`
	ReportKey    string `json:"report_key"`
	SubscribeKey string `json:"subscribe_key"`
	DetailKey    string `json:"detail_key"`
	ClusterID    string `json:"cluster_id"`

	StatusSignature       signatureVector `json:"status_signature"`
	SubscriptionSignature signatureVector `json:"subscription_signature"`
	// StateReadKey: der Leseschlüssel eines Geräts für den Stand (Uhr).
	StateReadKey stateReadKeyVector `json:"state_read_key"`

	Details detailsVector `json:"details"`
	// DetailsRollouts: Details mit einem hängenden Rollout (Name vorn).
	DetailsRollouts detailsVector `json:"details_rollouts"`

	// Notice: ein Hinweis der Art cve (Tag und verschlüsselter Kurztext).
	Notice noticeVector `json:"notice"`
	// NoticeCert: ein Hinweis der Art cert (ablaufendes Kern-Zertifikat).
	NoticeCert noticeVector `json:"notice_cert"`
	// NoticeNode: ein Hinweis der Art node (ungeplant verschwundener Node).
	NoticeNode noticeVector `json:"notice_node"`
	// NoticeSupport: ein Hinweis der Art support (Support-Ende der Kubernetes-Version).
	NoticeSupport noticeVector `json:"notice_support"`

	Sleep sleepVector `json:"sleep"`
	// SleepDST: Fensterränder in der übersprungenen und in der doppelten Stunde.
	SleepDST sleepVector `json:"sleep_dst"`
}

// sleepVector: eine Schlafzeit und Zeitpunkte mit dem erwarteten Ergebnis von
// Asleep, damit die Apps gleich rechnen. Zeiten in RFC 3339 (UTC).
type sleepVector struct {
	Schedule SleepSchedule `json:"schedule"`
	Cases    []sleepCase   `json:"cases"`
}

type sleepCase struct {
	At     string `json:"at"`
	Asleep bool   `json:"asleep"`
	Until  string `json:"until,omitempty"`
}

// sleepVectorTimes sind Ortszeiten in Europe/Berlin: Werktag, Nacht, Grenzen,
// Wochenende und beide Sommerzeit-Umstellungen 2027.
var sleepVectorTimes = []string{
	"2026-12-15 12:00", "2026-12-15 20:00", "2026-12-15 23:00", "2026-12-16 06:59",
	"2026-12-16 07:00", "2026-12-19 12:00", "2027-03-28 03:30", "2027-03-29 06:59",
	"2027-03-29 07:00", "2027-10-31 02:30", "2027-11-01 06:59", "2027-11-01 07:00",
}

// sleepDSTVectorTimes sind UTC-Zeiten rund um die Umstellungen am 28.03.2027
// (01:00Z) und 31.10.2027 (01:00Z).
var sleepDSTVectorTimes = []string{
	"2027-03-28T00:59:00Z", "2027-03-28T01:00:00Z", "2027-03-28T01:29:00Z", "2027-03-28T01:30:00Z",
	"2027-04-04T00:45:00Z", "2027-10-31T00:14:00Z", "2027-10-31T00:15:00Z", "2027-10-31T00:29:00Z",
	"2027-10-31T00:30:00Z", "2027-10-31T01:45:00Z", "2027-10-31T02:29:00Z", "2027-10-31T02:30:00Z",
}

func buildSleepVector(t *testing.T, schedule SleepSchedule, times []string) sleepVector {
	t.Helper()
	v := sleepVector{Schedule: schedule}
	for _, s := range times {
		at, err := time.Parse(time.RFC3339, s)
		if err != nil {
			at = berlin(t, s)
		}
		c := sleepCase{At: at.UTC().Format(time.RFC3339)}
		asleep, until := v.Schedule.Asleep(at)
		if c.Asleep = asleep; asleep {
			c.Until = until.UTC().Format(time.RFC3339)
		}
		v.Cases = append(v.Cases, c)
	}
	return v
}

type signatureVector struct {
	Key       string `json:"key"` // report_key oder subscribe_key
	Method    string `json:"method"`
	Path      string `json:"path"`
	Timestamp int64  `json:"timestamp"`
	Body      string `json:"body"`
	Signature string `json:"signature"`
}

type stateReadKeyVector struct {
	DeviceID string `json:"device_id"`
	Key      string `json:"key"`
}

type detailsVector struct {
	ClusterID string `json:"cluster_id"` // AAD
	Plaintext string `json:"plaintext"`
	Nonce     string `json:"nonce"`
	Blob      string `json:"blob"`
}

type noticeVector struct {
	ClusterID string `json:"cluster_id"` // AAD = cluster_id + "/" + kind
	Kind      string `json:"kind"`
	Key       string `json:"key"` // bei cve die CVE-Nummer, bei cert 64 Hex-Zeichen
	Tag       string `json:"tag"`
	Plaintext string `json:"plaintext"`
	Nonce     string `json:"nonce"`
	Blob      string `json:"blob"`
}

func fixedPushKey() [32]byte {
	var k [32]byte
	for i := range k {
		k[i] = byte(i)
	}
	return k
}

func buildVectors(t *testing.T) vectors {
	t.Helper()
	pk := fixedPushKey()
	keys := Derive(pk)
	cid := ClusterID(keys.Report, keys.Subscribe)

	statusBody := `{"replica":"0011223344556677","status":"red","time":"2025-12-09T17:06:40Z"}`
	statusPath := "/v1/clusters/" + cid + "/status"
	subBody := `{"platform":"ios","token":"` + strings.Repeat("ab", 32) + `","environment":"production","red":true,"yellow":false,"green":false,"details":true}`
	deviceID := strings.Repeat("0123456789abcdef", 2)
	subPath := "/v1/subscriptions/" + cid + "/" + deviceID

	d := Details{NodesNotReady: 1, PodsCrashing: 2, Names: []string{"node-a", "web-7d9f"}}
	var nonce [12]byte
	for i := range nonce {
		nonce[i] = byte(0xa0 + i)
	}
	blob, err := sealWithNonce(keys.Detail, cid, d, nonce)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}

	rollouts, err := detailsVectorFor(keys.Detail, cid, rolloutsVectorDetails(), rolloutsVectorNonce())
	if err != nil {
		t.Fatal(err)
	}

	noticePlain, err := json.Marshal(CVEDetails{ID: "CVE-2025-1767", Component: "kubelet", Severity: "high", Current: "1.31.2×3", Fixed: "1.31.5"})
	if err != nil {
		t.Fatal(err)
	}
	var noticeNonce [12]byte
	for i := range noticeNonce {
		noticeNonce[i] = byte(0xb0 + i)
	}
	noticeBlob, err := sealNoticeWithNonce(keys.Detail, cid, "cve", noticePlain, noticeNonce)
	if err != nil {
		t.Fatal(err)
	}

	certPlain, certNonce := certVectorPlain(), certVectorNonce()
	certBlob, err := sealCertWithNonce(keys.Detail, cid, certVectorDetails(), certNonce)
	if err != nil {
		t.Fatal(err)
	}

	supportNonce := supportVectorNonce()
	supportBlob, err := sealSupportWithNonce(keys.Detail, cid, supportVectorDetails, supportNonce)
	if err != nil {
		t.Fatal(err)
	}
	nodeNonce := nodeVectorNonce()
	nodeBlob, err := sealNodeWithNonce(keys.Detail, cid, nodeVectorDetails(), nodeNonce)
	if err != nil {
		t.Fatal(err)
	}

	return vectors{
		PushKey:      hex.EncodeToString(pk[:]),
		ReportKey:    hex.EncodeToString(keys.Report[:]),
		SubscribeKey: hex.EncodeToString(keys.Subscribe[:]),
		DetailKey:    hex.EncodeToString(keys.Detail[:]),
		ClusterID:    cid,
		StatusSignature: signatureVector{
			Key: "report_key", Method: "POST", Path: statusPath, Timestamp: vectorTimestamp, Body: statusBody,
			Signature: Sign(keys.Report[:], "POST", statusPath, vectorTimestamp, []byte(statusBody)),
		},
		SubscriptionSignature: signatureVector{
			Key: "subscribe_key", Method: "PUT", Path: subPath, Timestamp: vectorTimestamp, Body: subBody,
			Signature: Sign(keys.Subscribe[:], "PUT", subPath, vectorTimestamp, []byte(subBody)),
		},
		StateReadKey: stateReadKeyVector{
			DeviceID: deviceID,
			Key:      hex.EncodeToString(StateReadKey(keys.Subscribe[:], deviceID)),
		},
		Details: detailsVector{
			ClusterID: cid,
			Plaintext: string(plain),
			Nonce:     hex.EncodeToString(nonce[:]),
			Blob:      blob,
		},
		DetailsRollouts: rollouts,
		Notice: noticeVector{
			ClusterID: cid,
			Kind:      "cve",
			Key:       "CVE-2025-1767",
			Tag:       NoticeTag(keys.Detail, "cve", "CVE-2025-1767"),
			Plaintext: string(noticePlain),
			Nonce:     hex.EncodeToString(noticeNonce[:]),
			Blob:      noticeBlob,
		},
		NoticeCert: noticeVector{
			ClusterID: cid,
			Kind:      "cert",
			Key:       certVectorKey,
			Tag:       NoticeTag(keys.Detail, "cert", certVectorKey),
			Plaintext: certPlain,
			Nonce:     hex.EncodeToString(certNonce[:]),
			Blob:      certBlob,
		},
		NoticeNode: noticeVector{
			ClusterID: cid,
			Kind:      "node",
			Key:       nodeVectorKey,
			Tag:       NoticeTag(keys.Detail, "node", nodeVectorKey),
			Plaintext: nodeVectorPlain(),
			Nonce:     hex.EncodeToString(nodeNonce[:]),
			Blob:      nodeBlob,
		},
		NoticeSupport: noticeVector{
			ClusterID: cid,
			Kind:      "support",
			Key:       supportVectorKey,
			Tag:       NoticeTag(keys.Detail, "support", supportVectorKey),
			Plaintext: supportVectorPlain,
			Nonce:     hex.EncodeToString(supportNonce[:]),
			Blob:      supportBlob,
		},
		Sleep:    buildSleepVector(t, nightsAndWeekends(), sleepVectorTimes),
		SleepDST: buildSleepVector(t, dstEdges(), sleepDSTVectorTimes),
	}
}

// rolloutsVectorDetails: ein hängender Rollout und sein crashender Pod.
func rolloutsVectorDetails() Details {
	return Details{PodsCrashing: 1, RolloutsStuck: 1, Names: []string{"shop/web", "shop/web-7d9f-abcde"}}
}

func rolloutsVectorNonce() [12]byte {
	var nonce [12]byte
	for i := range nonce {
		nonce[i] = byte(0xc0 + i)
	}
	return nonce
}

func detailsVectorFor(key [32]byte, cid string, d Details, nonce [12]byte) (detailsVector, error) {
	blob, err := sealWithNonce(key, cid, d, nonce)
	if err != nil {
		return detailsVector{}, err
	}
	plain, err := json.Marshal(d)
	if err != nil {
		return detailsVector{}, err
	}
	return detailsVector{ClusterID: cid, Plaintext: string(plain), Nonce: hex.EncodeToString(nonce[:]), Blob: blob}, nil
}

func loadVectors(t *testing.T) vectors {
	t.Helper()
	if *update {
		out, err := json.MarshalIndent(buildVectors(t), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(vectorsPath, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatalf("Testvektoren fehlen (go test ./internal/pushproto -update): %v", err)
	}
	var v vectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func unhex32(t *testing.T, s string) [32]byte {
	t.Helper()
	k, err := ParsePushKey(s)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestDeriveMatchesVectors(t *testing.T) {
	v := loadVectors(t)
	keys := Derive(unhex32(t, v.PushKey))
	if got := hex.EncodeToString(keys.Report[:]); got != v.ReportKey {
		t.Errorf("report_key = %s, want %s", got, v.ReportKey)
	}
	if got := hex.EncodeToString(keys.Subscribe[:]); got != v.SubscribeKey {
		t.Errorf("subscribe_key = %s, want %s", got, v.SubscribeKey)
	}
	if got := hex.EncodeToString(keys.Detail[:]); got != v.DetailKey {
		t.Errorf("detail_key = %s, want %s", got, v.DetailKey)
	}
	if got := ClusterID(keys.Report, keys.Subscribe); got != v.ClusterID || len(got) != 32 {
		t.Errorf("cluster_id = %s, want %s", got, v.ClusterID)
	}
}

func TestVectorsAreUpToDate(t *testing.T) {
	want := buildVectors(t)
	if got := loadVectors(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("vectors.json veraltet, mit -update neu schreiben:\n got %+v\nwant %+v", got, want)
	}
}

// Der erwartete Schlüssel ist außerhalb von Go berechnet (Python, hmac):
// Er hält Kontext und Trennzeichen fest, auch wenn jemand -update aufruft.
func TestStateReadKeyVector(t *testing.T) {
	const want = "53cfc26a2572c438e42b0b22357dc3d8d04aa12a320a6e828358eebe2ec70097"
	v := loadVectors(t)
	sub := unhex32(t, v.SubscribeKey)
	if v.StateReadKey.Key != want {
		t.Errorf("vector state_read_key = %q, want %s", v.StateReadKey.Key, want)
	}
	if got := hex.EncodeToString(StateReadKey(sub[:], "0123456789abcdef0123456789abcdef")); got != want {
		t.Errorf("StateReadKey = %q, want %s", got, want)
	}
}

func TestSignMatchesVectors(t *testing.T) {
	v := loadVectors(t)
	for name, c := range map[string]struct {
		sv  signatureVector
		key string
	}{
		"status":       {v.StatusSignature, v.ReportKey},
		"subscription": {v.SubscriptionSignature, v.SubscribeKey},
	} {
		key, _ := hex.DecodeString(c.key)
		if got := Sign(key, c.sv.Method, c.sv.Path, c.sv.Timestamp, []byte(c.sv.Body)); got != c.sv.Signature {
			t.Errorf("%s: Sign = %s, want %s", name, got, c.sv.Signature)
		}
		now := time.Unix(c.sv.Timestamp, 0)
		if err := Verify(key, c.sv.Method, c.sv.Path, strconv.FormatInt(c.sv.Timestamp, 10), c.sv.Signature, []byte(c.sv.Body), now); err != nil {
			t.Errorf("%s: Verify: %v", name, err)
		}
	}
}

func TestVerifyRejectsStaleAndWrongPath(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	now := time.Unix(vectorTimestamp, 0)
	body := []byte(`{"x":1}`)
	sig := Sign(key, "POST", "/v1/clusters/a/status", vectorTimestamp-301, body)

	err := Verify(key, "POST", "/v1/clusters/a/status", strconv.Itoa(vectorTimestamp-301), sig, body, now)
	if !errors.Is(err, ErrStale) {
		t.Errorf("301 s alt: err = %v, want ErrStale", err)
	}
	future := Sign(key, "POST", "/v1/clusters/a/status", vectorTimestamp+301, body)
	err = Verify(key, "POST", "/v1/clusters/a/status", strconv.Itoa(vectorTimestamp+301), future, body, now)
	if !errors.Is(err, ErrStale) {
		t.Errorf("301 s Zukunft: err = %v, want ErrStale", err)
	}
	ok := Sign(key, "POST", "/v1/clusters/a/status", vectorTimestamp-300, body)
	if err := Verify(key, "POST", "/v1/clusters/a/status", strconv.Itoa(vectorTimestamp-300), ok, body, now); err != nil {
		t.Errorf("300 s alt muss gelten: %v", err)
	}
	// Unterschrift für anderen Pfad
	err = Verify(key, "POST", "/v1/clusters/b/status", strconv.Itoa(vectorTimestamp-300), ok, body, now)
	if !errors.Is(err, ErrBadSignature) {
		t.Errorf("anderer Pfad: err = %v, want ErrBadSignature", err)
	}
	// anderer Body, andere Methode
	if err := Verify(key, "POST", "/v1/clusters/a/status", strconv.Itoa(vectorTimestamp-300), ok, []byte(`{"x":2}`), now); !errors.Is(err, ErrBadSignature) {
		t.Errorf("anderer Body: err = %v", err)
	}
	if err := Verify(key, "PUT", "/v1/clusters/a/status", strconv.Itoa(vectorTimestamp-300), ok, body, now); !errors.Is(err, ErrBadSignature) {
		t.Errorf("andere Methode: err = %v", err)
	}
	// kaputte Kopfzeilen
	if err := Verify(key, "POST", "/p", "abc", ok, body, now); !errors.Is(err, ErrBadSignature) {
		t.Errorf("kein Zeitstempel: err = %v", err)
	}
	if err := Verify(key, "POST", "/p", "", "", body, now); !errors.Is(err, ErrBadSignature) {
		t.Errorf("leer: err = %v", err)
	}
}

func TestSealOpenRoundTrip(t *testing.T) {
	keys := Derive(fixedPushKey())
	cid := ClusterID(keys.Report, keys.Subscribe)
	in := Details{NodesNotReady: 2, PodsCrashing: 1, Names: []string{"a", "b"}}
	blob, err := SealDetails(keys.Detail, cid, in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := OpenDetails(keys.Detail, cid, blob)
	if err != nil {
		t.Fatal(err)
	}
	if out.NodesNotReady != 2 || out.PodsCrashing != 1 || strings.Join(out.Names, ",") != "a,b" {
		t.Errorf("out = %+v", out)
	}
	// zwei Aufrufe: unterschiedliche Nonce
	blob2, _ := SealDetails(keys.Detail, cid, in)
	if blob == blob2 {
		t.Error("Nonce wird wiederverwendet")
	}
}

func TestOpenMatchesVectors(t *testing.T) {
	v := loadVectors(t)
	dk := unhex32(t, v.DetailKey)
	d, err := OpenDetails(dk, v.Details.ClusterID, v.Details.Blob)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(d)
	if string(got) != v.Details.Plaintext {
		t.Errorf("plaintext = %s, want %s", got, v.Details.Plaintext)
	}
}

// Verhalten: Der Rollout-Vektor ist mit fester Nonce aus dem Go-Code
// reproduzierbar, hat den vereinbarten Klartext und lässt sich öffnen.
func TestDetailsVectorRollouts(t *testing.T) {
	v := loadVectors(t)
	if v.DetailsRollouts.ClusterID != v.ClusterID || v.DetailsRollouts.Nonce != "c0c1c2c3c4c5c6c7c8c9cacb" {
		t.Fatalf("details_rollouts: cluster_id/nonce = %q/%q", v.DetailsRollouts.ClusterID, v.DetailsRollouts.Nonce)
	}
	const wantPlain = `{"nodes_not_ready":0,"pods_crashing":1,"rollouts_stuck":1,"names":["shop/web","shop/web-7d9f-abcde"]}`
	if v.DetailsRollouts.Plaintext != wantPlain {
		t.Errorf("plaintext = %s, want %s", v.DetailsRollouts.Plaintext, wantPlain)
	}
	dk := unhex32(t, v.DetailKey)
	blob, err := sealWithNonce(dk, v.ClusterID, rolloutsVectorDetails(), rolloutsVectorNonce())
	if err != nil {
		t.Fatal(err)
	}
	if blob != v.DetailsRollouts.Blob {
		t.Errorf("blob = %s, want %s", blob, v.DetailsRollouts.Blob)
	}
	d, err := OpenDetails(dk, v.DetailsRollouts.ClusterID, v.DetailsRollouts.Blob)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(d); string(got) != wantPlain {
		t.Errorf("opened = %s", got)
	}
}

// Verhalten: Ohne hängende Rollouts fehlt der Schlüssel, ältere Meldungen
// bleiben Byte für Byte gleich.
func TestDetailsNoRolloutsKeyOmitted(t *testing.T) {
	b, err := json.Marshal(Details{NodesNotReady: 1, Names: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "rollouts_stuck") {
		t.Errorf("json = %s", b)
	}
}

func TestOpenRejectsOtherClusterID(t *testing.T) {
	keys := Derive(fixedPushKey())
	cid := ClusterID(keys.Report, keys.Subscribe)
	blob, err := SealDetails(keys.Detail, cid, Details{Names: []string{"x"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenDetails(keys.Detail, strings.Repeat("0", 32), blob); err == nil {
		t.Error("fremde cluster_id (AAD) akzeptiert")
	}
	if _, err := OpenDetails(keys.Detail, cid, "!!!"); err == nil {
		t.Error("kaputtes Base64 akzeptiert")
	}
	if _, err := OpenDetails(keys.Detail, cid, base64.StdEncoding.EncodeToString([]byte("kurz"))); err == nil {
		t.Error("zu kurzer Blob akzeptiert")
	}
}

func TestSealDetailsStaysUnder2048(t *testing.T) {
	keys := Derive(fixedPushKey())
	cid := ClusterID(keys.Report, keys.Subscribe)
	var names []string
	for i := 0; i < 20; i++ {
		names = append(names, strings.Repeat("n", 500))
	}
	blob, err := SealDetails(keys.Detail, cid, Details{NodesNotReady: 20, Names: names})
	if err != nil {
		t.Fatal(err)
	}
	if len(blob) > MaxDetails {
		t.Fatalf("len = %d > %d", len(blob), MaxDetails)
	}
	d, err := OpenDetails(keys.Detail, cid, blob)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Names) > 3 {
		t.Errorf("%d Namen", len(d.Names))
	}
	if d.NodesNotReady != 20 {
		t.Errorf("Zähler verloren: %+v", d)
	}
	// kurze Namen bleiben unverkürzt
	short, _ := SealDetails(keys.Detail, cid, Details{Names: []string{"a", "b", "c", "d", "e"}})
	d, _ = OpenDetails(keys.Detail, cid, short)
	if strings.Join(d.Names, ",") != "a,b,c" {
		t.Errorf("Namen = %v, want a,b,c", d.Names)
	}
}

func TestParsePushKeyRejectsShortAndNonHex(t *testing.T) {
	good := strings.Repeat("ab", 32)
	if _, err := ParsePushKey("  " + good + "\n"); err != nil {
		t.Errorf("Leerraum am Rand: %v", err)
	}
	for name, s := range map[string]string{
		"kurz":     good[:62],
		"lang":     good + "00",
		"kein hex": strings.Repeat("zz", 32),
		"leer":     "",
		"innen":    good[:10] + " " + good[11:],
	} {
		if _, err := ParsePushKey(s); err == nil {
			t.Errorf("%s: akzeptiert", name)
		}
	}
}

// certVectorKey: der Schlüssel des Cert-Vektors (64 Hex-Zeichen, fest).
const certVectorKey = "5f2b5f2b5f2b5f2b5f2b5f2b5f2b5f2b5f2b5f2b5f2b5f2b5f2b5f2b5f2b5f2b"

func certVectorDetails() CertDetails {
	return CertDetails{Kind: "kubelet", Name: "node-3", CN: "node-3", NotAfter: "2027-01-04"}
}

func certVectorPlain() string {
	return `{"k":"kubelet","n":"node-3","cn":"node-3","na":"2027-01-04"}`
}

func certVectorNonce() [12]byte {
	var nonce [12]byte
	for i := range nonce {
		nonce[i] = byte(0xd0 + i)
	}
	return nonce
}

// Verhalten: Die Art cert hat die Stufen d30 < d7 < d1 < expired und ist als
// Schwelle zulässig.
func TestNoticeKindsCert(t *testing.T) {
	for i, l := range []string{"d30", "d7", "d1", "expired"} {
		if got := LevelRank("cert", l); got != i+1 {
			t.Errorf("LevelRank(cert,%s) = %d, want %d", l, got, i+1)
		}
	}
	if LevelRank("cert", "d7") != 2 {
		t.Error("d7 muss Rang 2 haben")
	}
	if !ValidNoticeMin(map[string]string{"cve": "high", "cert": "d30"}) {
		t.Error("cve+cert-Schwellen müssen gültig sein")
	}
	if ValidNoticeMin(map[string]string{"cert": "high"}) {
		t.Error("cve-Stufe bei cert darf nicht gelten")
	}
}

// Verhalten: Der cert-Vektor ist mit fester Nonce reproduzierbar, hat den
// vereinbarten Klartext und lässt sich öffnen.
func TestSealCertVector(t *testing.T) {
	v := loadVectors(t)
	n := v.NoticeCert
	if n.ClusterID != v.ClusterID || n.Kind != "cert" || n.Key != certVectorKey || n.Nonce != "d0d1d2d3d4d5d6d7d8d9dadb" {
		t.Fatalf("notice_cert: %+v", n)
	}
	if n.Plaintext != certVectorPlain() {
		t.Errorf("plaintext = %s", n.Plaintext)
	}
	dk := unhex32(t, v.DetailKey)
	if want := NoticeTag(dk, "cert", n.Key); n.Tag != want {
		t.Errorf("tag = %s, want %s", n.Tag, want)
	}
	blob, err := sealCertWithNonce(dk, v.ClusterID, certVectorDetails(), certVectorNonce())
	if err != nil {
		t.Fatal(err)
	}
	if blob != n.Blob {
		t.Errorf("blob = %s, want %s", blob, n.Blob)
	}
	plain, err := OpenNotice(dk, n.ClusterID, "cert", n.Blob)
	if err != nil || string(plain) != n.Plaintext {
		t.Errorf("open = %s, %v", plain, err)
	}
}

// Verhalten: Zu lange Namen werden gekürzt (erst CN, dann Name), bis der Blob
// passt; die Kürzung zählt Runen, nie Bytes.
func TestSealCertFitsLongNames(t *testing.T) {
	keys := Derive(fixedPushKey())
	cid := ClusterID(keys.Report, keys.Subscribe)
	long := strings.Repeat("ä", 300)
	blob, err := SealCert(keys.Detail, cid, CertDetails{Kind: "kubelet", Name: long, CN: long, NotAfter: "2027-01-04"})
	if err != nil {
		t.Fatal(err)
	}
	if len(blob) > MaxNoticeBlob {
		t.Fatalf("blob = %d bytes", len(blob))
	}
	plain, err := OpenNotice(keys.Detail, cid, "cert", blob)
	if err != nil {
		t.Fatal(err)
	}
	var d CertDetails
	if err := json.Unmarshal(plain, &d); err != nil {
		t.Fatalf("keine gültige JSON/UTF-8: %v", err)
	}
	if d.NotAfter != "2027-01-04" || d.Kind != "kubelet" {
		t.Errorf("d = %+v", d)
	}
	if len(d.CN) >= len(d.Name) && d.CN != "" {
		t.Errorf("CN muss zuerst gekürzt werden: cn=%d name=%d", len(d.CN), len(d.Name))
	}
}

// nodeVectorKey: der Schlüssel des Node-Vektors (Name ":" creationTimestamp).
const nodeVectorKey = "node-3:2026-12-01T08:00:00Z"

func nodeVectorDetails() NodeDetails {
	return NodeDetails{Name: "node-3", At: "2026-12-20T10:30:00Z", State: "notready", Minutes: 12, Unplanned: true}
}

func nodeVectorPlain() string {
	return `{"n":"node-3","t":"2026-12-20T10:30:00Z","s":"notready","m":12,"u":true}`
}

func nodeVectorNonce() [12]byte {
	var nonce [12]byte
	for i := range nonce {
		nonce[i] = byte(0xe0 + i)
	}
	return nonce
}

// Verhalten: Die Art node hat genau die Stufe lost, löst nur ausdrücklich auf
// und ist als Schwelle zulässig.
func TestNoticeKindsNode(t *testing.T) {
	if LevelRank("node", "lost") != 1 {
		t.Error("lost muss Rang 1 haben")
	}
	if LevelRank("node", "high") != 0 {
		t.Error("fremde Stufe bei node darf nicht gelten")
	}
	if !ExplicitResolveKinds["node"] {
		t.Error("node muss ausdrücklich auflösen")
	}
	if !ValidNoticeMin(map[string]string{"cve": "high", "cert": "d7", "node": "lost"}) {
		t.Error("node-Schwelle muss gültig sein")
	}
	if ValidNoticeMin(map[string]string{"node": "d7"}) {
		t.Error("cert-Stufe bei node darf nicht gelten")
	}
}

// Verhalten: Der node-Vektor ist mit fester Nonce reproduzierbar, hat den
// vereinbarten Klartext und lässt sich öffnen.
func TestSealNodeVector(t *testing.T) {
	v := loadVectors(t)
	n := v.NoticeNode
	if n.ClusterID != v.ClusterID || n.Kind != "node" || n.Key != nodeVectorKey || n.Nonce != "e0e1e2e3e4e5e6e7e8e9eaeb" {
		t.Fatalf("notice_node: %+v", n)
	}
	if n.Plaintext != nodeVectorPlain() {
		t.Errorf("plaintext = %s", n.Plaintext)
	}
	dk := unhex32(t, v.DetailKey)
	if want := NoticeTag(dk, "node", n.Key); n.Tag != want {
		t.Errorf("tag = %s, want %s", n.Tag, want)
	}
	blob, err := sealNodeWithNonce(dk, v.ClusterID, nodeVectorDetails(), nodeVectorNonce())
	if err != nil {
		t.Fatal(err)
	}
	if blob != n.Blob {
		t.Errorf("blob = %s, want %s", blob, n.Blob)
	}
	plain, err := OpenNotice(dk, n.ClusterID, "node", n.Blob)
	if err != nil || string(plain) != n.Plaintext {
		t.Errorf("open = %s, %v", plain, err)
	}
}

// Verhalten: Ein zu langer Name wird (um Runen, nie Bytes) gekürzt, bis der
// Blob passt; alle anderen Felder bleiben, der Blob hat höchstens 256 Zeichen.
func TestSealNodeFitsLongName(t *testing.T) {
	keys := Derive(fixedPushKey())
	cid := ClusterID(keys.Report, keys.Subscribe)
	long := strings.Repeat("ä", 400)
	d := nodeVectorDetails()
	d.Name = long
	blob, err := SealNode(keys.Detail, cid, d)
	if err != nil {
		t.Fatal(err)
	}
	if len(blob) > MaxNoticeBlob {
		t.Fatalf("blob = %d bytes", len(blob))
	}
	plain, err := OpenNotice(keys.Detail, cid, "node", blob)
	if err != nil {
		t.Fatal(err)
	}
	var got NodeDetails
	if err := json.Unmarshal(plain, &got); err != nil {
		t.Fatalf("keine gültige JSON/UTF-8: %v", err)
	}
	if got.Name == "" || got.Name == long || !strings.HasPrefix(long, got.Name) {
		t.Errorf("Name nicht gekürzt: %d Runen", len([]rune(got.Name)))
	}
	if got.At != d.At || got.State != d.State || got.Minutes != d.Minutes || !got.Unplanned {
		t.Errorf("d = %+v", got)
	}
}

// Der Einstellungs-Schlüssel kommt aus push_key (nur der Agent hat ihn),
// nicht aus report_key, den auch der Relay kennt.
func TestDeriveSettingsKeyNotFromReportKey(t *testing.T) {
	k := Derive(fixedPushKey())
	if k.Settings == ([32]byte{}) || k.Settings == k.Report || k.Settings == k.Detail || k.Settings == k.Subscribe {
		t.Fatal("settings key must be its own derived key")
	}
	fromReport, err := hkdf.Key(sha256.New, k.Report[:], nil, "kube-pulse settings v1", 32)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(fromReport, k.Settings[:]) {
		t.Fatal("settings key must not be derivable from report_key")
	}
}

const (
	supportVectorKey   = "1.35/60"
	supportVectorPlain = `{"v":"1.35","e":"2027-02-28"}`
)

var supportVectorDetails = SupportDetails{Version: "1.35", Ends: "2027-02-28"}

func supportVectorNonce() [12]byte {
	var nonce [12]byte
	for i := range nonce {
		nonce[i] = byte(0xf0 + i)
	}
	return nonce
}

// Verhalten: Die Art support hat genau die Stufe due (der Zeitpunkt steckt nur
// im Tag), löst nur ausdrücklich auf und ist als Schwelle zulässig.
func TestNoticeKindsSupport(t *testing.T) {
	if got := NoticeKinds["support"]; len(got) != 1 || got[0] != "due" {
		t.Errorf("support levels = %v, want [due]", got)
	}
	if !ExplicitResolveKinds["support"] {
		t.Error("support muss ausdrücklich auflösen")
	}
	if !ValidNoticeMin(map[string]string{"node": "lost", "support": "due"}) {
		t.Error("support-Schwelle muss gültig sein")
	}
	if ValidNoticeMin(map[string]string{"support": "lost"}) {
		t.Error("node-Stufe bei support darf nicht gelten")
	}
}

// Verhalten: Der support-Vektor ist mit fester Nonce reproduzierbar, hat den
// vereinbarten Klartext und lässt sich öffnen.
func TestSealSupportVector(t *testing.T) {
	v := loadVectors(t)
	n := v.NoticeSupport
	if n.ClusterID != v.ClusterID || n.Kind != "support" || n.Key != supportVectorKey || n.Plaintext != supportVectorPlain {
		t.Fatalf("notice_support: %+v", n)
	}
	dk := unhex32(t, v.DetailKey)
	if want := NoticeTag(dk, "support", n.Key); n.Tag != want {
		t.Errorf("tag = %s, want %s", n.Tag, want)
	}
	blob, err := sealSupportWithNonce(dk, v.ClusterID, supportVectorDetails, supportVectorNonce())
	if err != nil || blob != n.Blob {
		t.Errorf("blob = %s, %v, want %s", blob, err, n.Blob)
	}
	plain, err := OpenNotice(dk, n.ClusterID, "support", n.Blob)
	if err != nil || string(plain) != n.Plaintext {
		t.Errorf("open = %s, %v", plain, err)
	}
}
