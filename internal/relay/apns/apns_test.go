package apns

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
)

const goodToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func writeKey(t *testing.T, curve elliptic.Curve) (string, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key.p8")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, key
}

type fixture struct {
	client *Client
	key    *ecdsa.PrivateKey
	now    *time.Time
	mu     *sync.Mutex
}

func (f fixture) advance(d time.Duration) {
	f.mu.Lock()
	*f.now = f.now.Add(d)
	f.mu.Unlock()
}

func setup(t *testing.T, h http.HandlerFunc) fixture {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	path, key := writeKey(t, elliptic.P256())
	now := time.Unix(1_800_000_000, 0)
	var mu sync.Mutex
	c, err := New(Config{
		KeyFile: path, KeyID: "KEY123", TeamID: "TEAM456", Topic: "io.example.app",
		BaseURL: srv.URL, HTTP: srv.Client(),
		Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return fixture{client: c, key: key, now: &now, mu: &mu}
}

func TestSendHeaders(t *testing.T) {
	var got http.Header
	var gotPath, gotMethod, gotProto string
	var gotBody []byte
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		gotPath, gotMethod, gotProto = r.URL.Path, r.Method, r.Proto
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	})
	if err := f.client.Send(context.Background(), "ios", goodToken, deliver.Message{ClusterID: "cluster1", Status: "red"}); err != nil {
		t.Fatal(err)
	}
	if gotMethod != "POST" || gotPath != "/3/device/"+goodToken {
		t.Fatalf("request %s %s", gotMethod, gotPath)
	}
	if gotProto != "HTTP/2.0" {
		t.Errorf("proto %s", gotProto)
	}
	want := map[string]string{
		"Apns-Topic": "io.example.app", "Apns-Push-Type": "alert", "Apns-Priority": "10",
		"Apns-Collapse-Id": "cluster1", "Content-Type": "application/json",
	}
	for k, v := range want {
		if got.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, got.Get(k), v)
		}
	}
	if !strings.HasPrefix(got.Get("Authorization"), "bearer ") || strings.Count(got.Get("Authorization"), ".") != 2 {
		t.Errorf("authorization %q", got.Get("Authorization"))
	}
	if string(gotBody) != string(Payload("cluster1", "red", "")) {
		t.Errorf("body %q", gotBody)
	}
}

func TestSendOmitsEmptyCollapseID(t *testing.T) {
	var has bool
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		_, has = r.Header["Apns-Collapse-Id"]
	})
	if err := f.client.Send(context.Background(), "ios", goodToken, deliver.Message{}); err != nil {
		t.Fatal(err)
	}
	if has {
		t.Error("collapse-id header set despite empty value")
	}
}

func TestJWTVerifiesWithPublicKey(t *testing.T) {
	var auth string
	f := setup(t, func(w http.ResponseWriter, r *http.Request) { auth = r.Header.Get("Authorization") })
	if err := f.client.Send(context.Background(), "ios", goodToken, deliver.Message{ClusterID: "c"}); err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(strings.TrimPrefix(auth, "bearer "), ".")
	if len(parts) != 3 {
		t.Fatalf("parts %d", len(parts))
	}
	dec := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var hdr struct{ Alg, Kid string }
	if err := json.Unmarshal(dec(parts[0]), &hdr); err != nil {
		t.Fatal(err)
	}
	if hdr.Alg != "ES256" || hdr.Kid != "KEY123" {
		t.Errorf("header %+v", hdr)
	}
	var cl struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}
	if err := json.Unmarshal(dec(parts[1]), &cl); err != nil {
		t.Fatal(err)
	}
	if cl.Iss != "TEAM456" || cl.Iat != 1_800_000_000 {
		t.Errorf("claims %+v", cl)
	}
	sig := dec(parts[2])
	if len(sig) != 64 {
		t.Fatalf("sig len %d", len(sig))
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(&f.key.PublicKey, sum[:], r, s) {
		t.Error("signature does not verify")
	}
}

func TestJWTReusedThenRenewedAfter50Min(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
	})
	send := func() {
		if err := f.client.Send(context.Background(), "ios", goodToken, deliver.Message{ClusterID: "c"}); err != nil {
			t.Fatal(err)
		}
	}
	send()
	f.advance(49 * time.Minute)
	send()
	f.advance(2 * time.Minute) // 51 min since issue
	send()
	if auths[0] != auths[1] {
		t.Error("JWT not reused within 50 min")
	}
	if auths[2] == auths[0] {
		t.Error("JWT not renewed after 50 min")
	}
}

func TestBadTokenMapsToErrBadToken(t *testing.T) {
	cases := []struct {
		status int
		reason string
		want   error
	}{
		{400, "BadDeviceToken", ErrBadToken},
		{400, "DeviceTokenNotForTopic", ErrBadToken},
		{410, "Unregistered", ErrBadToken},
		{400, "PayloadEmpty", ErrRejected},
		{404, "", ErrRejected},
		{429, "TooManyRequests", ErrUnavailable},
		{500, "InternalServerError", ErrUnavailable},
		{503, "", ErrUnavailable},
	}
	for _, c := range cases {
		f := setup(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			if c.reason != "" {
				_, _ = w.Write([]byte(`{"reason":"` + c.reason + `"}`))
			}
		})
		err := f.client.Send(context.Background(), "ios", goodToken, deliver.Message{ClusterID: "c"})
		if !errors.Is(err, c.want) {
			t.Errorf("%d %s: got %v, want %v", c.status, c.reason, err, c.want)
		}
		if err != nil && c.reason != "" && !strings.Contains(err.Error(), c.reason) {
			t.Errorf("error %q lacks reason", err)
		}
		if err != nil && strings.Contains(err.Error(), goodToken) {
			t.Error("error leaks device token")
		}
	}
}

func TestExpiredProviderTokenDropsCachedJWT(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		n := len(auths)
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"reason":"ExpiredProviderToken"}`))
		}
	})
	err := f.client.Send(context.Background(), "ios", goodToken, deliver.Message{ClusterID: "c"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
	f.advance(time.Second) // new iat -> different JWT
	if err := f.client.Send(context.Background(), "ios", goodToken, deliver.Message{ClusterID: "c"}); err != nil {
		t.Fatal(err)
	}
	if auths[0] == auths[1] {
		t.Error("JWT not renewed after 403")
	}
}

func TestNetworkErrorIsUnavailable(t *testing.T) {
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.client.Send(ctx, "ios", goodToken, deliver.Message{ClusterID: "c"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("got %v", err)
	}
}

func TestSendRejectsInvalidInputWithoutRequest(t *testing.T) {
	var hits int
	f := setup(t, func(w http.ResponseWriter, r *http.Request) { hits++ })
	for _, tok := range []string{"../x", "zz", "", "abc/def", goodToken + "?x=1"} {
		if err := f.client.Send(context.Background(), "ios", tok, deliver.Message{ClusterID: "c"}); !errors.Is(err, ErrBadToken) {
			t.Errorf("token %q: got %v, want ErrBadToken", tok, err)
		}
	}
	if err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c"}); !errors.Is(err, ErrRejected) {
		t.Errorf("platform: got %v", err)
	}
	if hits != 0 {
		t.Errorf("%d requests made", hits)
	}
}

func TestPayloadShape(t *testing.T) {
	var p struct {
		APS struct {
			Alert struct {
				LocKey string `json:"loc-key"`
			} `json:"alert"`
			Mutable int    `json:"mutable-content"`
			Sound   string `json:"sound"`
		} `json:"aps"`
		CID string  `json:"cid"`
		ST  string  `json:"st"`
		D   *string `json:"d"`
	}
	if err := json.Unmarshal(Payload("abc", "red", "ZGV0YWls"), &p); err != nil {
		t.Fatal(err)
	}
	if p.APS.Alert.LocKey != "push.generic" || p.APS.Mutable != 1 || p.APS.Sound != "default" ||
		p.CID != "abc" || p.ST != "red" || p.D == nil || *p.D != "ZGV0YWls" {
		t.Errorf("payload %+v", p)
	}
	var m map[string]any
	if err := json.Unmarshal(Payload("abc", "green", ""), &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["d"]; ok {
		t.Error("d present without details")
	}
	if b := Payload("abc", "red", strings.Repeat("A", 2048)); len(b) > 4096 {
		t.Errorf("payload %d bytes", len(b))
	}
}

func TestNewRejectsNonP256Key(t *testing.T) {
	path, _ := writeKey(t, elliptic.P384())
	_, err := New(Config{KeyFile: path, KeyID: "k", TeamID: "t", Topic: "x"})
	if err == nil {
		t.Fatal("expected error")
	}
	garbage := filepath.Join(t.TempDir(), "g.p8")
	if err := os.WriteFile(garbage, []byte("SECRET-GARBAGE"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = New(Config{KeyFile: garbage, KeyID: "k", TeamID: "t", Topic: "x"})
	if err == nil || strings.Contains(err.Error(), "SECRET-GARBAGE") {
		t.Errorf("err %v", err)
	}
}

func TestNewRequiresFields(t *testing.T) {
	path, _ := writeKey(t, elliptic.P256())
	for _, c := range []Config{
		{KeyFile: path, TeamID: "t", Topic: "x"},
		{KeyFile: path, KeyID: "k", Topic: "x"},
		{KeyFile: path, KeyID: "k", TeamID: "t"},
		{KeyID: "k", TeamID: "t", Topic: "x"},
	} {
		if _, err := New(c); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	c, err := New(Config{KeyFile: path, KeyID: "k", TeamID: "t", Topic: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if c.baseURL != "https://api.push.apple.com" {
		t.Errorf("default base %q", c.baseURL)
	}
}

// Verhalten: Fehler in der Einrichtung (Topic, Zertifikat, sonstige 403)
// verbrauchen keinen Alarm: ErrConfig (ein ErrUnavailable, also erneuter
// Versuch). Fehler der einzelnen Nachricht bleiben ErrRejected.
func TestConfigFailuresAreRetried(t *testing.T) {
	cases := []struct {
		status int
		reason string
		want   error
		config bool
	}{
		{400, "BadTopic", ErrUnavailable, true},
		{400, "TopicDisallowed", ErrUnavailable, true},
		{400, "MissingTopic", ErrUnavailable, true},
		{403, "BadCertificate", ErrUnavailable, true},
		{403, "BadCertificateEnvironment", ErrUnavailable, true},
		{403, "Forbidden", ErrUnavailable, true},
		{403, "", ErrUnavailable, true},
		{403, "InvalidProviderToken", ErrUnavailable, false},
		{403, "ExpiredProviderToken", ErrUnavailable, false},
		{413, "PayloadTooLarge", ErrRejected, false},
		{400, "BadMessageId", ErrRejected, false},
		{400, "BadCollapseId", ErrRejected, false},
		{400, "BadPriority", ErrRejected, false},
	}
	for _, c := range cases {
		f := setup(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			if c.reason != "" {
				_, _ = w.Write([]byte(`{"reason":"` + c.reason + `"}`))
			}
		})
		err := f.client.Send(context.Background(), "ios", goodToken, deliver.Message{ClusterID: "c"})
		if !errors.Is(err, c.want) || errors.Is(err, ErrConfig) != c.config {
			t.Errorf("%d %s: got %v, want %v (config %v)", c.status, c.reason, err, c.want, c.config)
		}
		if err != nil && strings.Contains(err.Error(), goodToken) {
			t.Error("error leaks device token")
		}
	}
}

// Verhalten: Scheitern zwei gleichzeitige Sendungen mit demselben JWT, wird
// höchstens einmal neu unterschrieben – das zweite 403 verwirft nicht den
// inzwischen neuen JWT.
func TestConcurrentProviderToken403sRemintOnce(t *testing.T) {
	var mu sync.Mutex
	var first string
	var auths []string
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		a := r.Header.Get("Authorization")
		mu.Lock()
		if first == "" {
			first = a
		}
		old := a == first
		auths = append(auths, a)
		mu.Unlock()
		if old {
			arrived <- struct{}{}
			<-release
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"reason":"ExpiredProviderToken"}`))
		}
	})
	// Ein JWT vorab erzeugen, damit beide Sendungen denselben benutzen.
	if _, err := f.client.providerToken(); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { errs <- f.client.Send(context.Background(), "ios", goodToken, deliver.Message{ClusterID: "c"}) }()
	}
	<-arrived
	<-arrived
	release <- struct{}{} // erstes 403: JWT verworfen
	if err := <-errs; !errors.Is(err, ErrUnavailable) {
		t.Fatalf("first: %v", err)
	}
	f.advance(time.Second)
	if err := f.client.Send(context.Background(), "ios", goodToken, deliver.Message{ClusterID: "c"}); err != nil {
		t.Fatal(err) // neuer JWT
	}
	release <- struct{}{} // zweites 403 mit dem alten JWT
	if err := <-errs; !errors.Is(err, ErrUnavailable) {
		t.Fatalf("second: %v", err)
	}
	if err := f.client.Send(context.Background(), "ios", goodToken, deliver.Message{ClusterID: "c"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(auths) != 4 || auths[2] == first || auths[3] != auths[2] {
		t.Fatalf("JWT re-minted more than once: %d requests, new=%v same=%v", len(auths), auths[2] != first, auths[3] == auths[2])
	}
}

func TestPayloadNotice(t *testing.T) {
	var p map[string]any
	m := deliver.Message{ClusterID: "abc", Status: "notice_new", Kind: "cve", Count: 3, Level: "high"}
	if err := json.Unmarshal(PayloadFor(m), &p); err != nil {
		t.Fatal(err)
	}
	aps := p["aps"].(map[string]any)
	if aps["alert"].(map[string]any)["loc-key"] != "push.notice" || aps["mutable-content"] != float64(1) || aps["sound"] != "default" {
		t.Errorf("aps %+v", aps)
	}
	if p["cid"] != "abc" || p["st"] != "notice_new" || p["k"] != "cve" || p["n"] != float64(3) || p["lvl"] != "high" {
		t.Errorf("payload %+v", p)
	}
	if _, ok := p["d"]; ok {
		t.Error("d present without details")
	}
	m.Count, m.Details = 1, "ZGV0YWls"
	p = nil
	_ = json.Unmarshal(PayloadFor(m), &p)
	if p["d"] != "ZGV0YWls" || p["n"] != float64(1) {
		t.Errorf("single notice %+v", p)
	}
}

func TestSendNoticeCollapseID(t *testing.T) {
	var got http.Header
	var body []byte
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		body, _ = io.ReadAll(r.Body)
	})
	m := deliver.Message{ClusterID: "cluster1", Status: "notice_new", Kind: "cve", Count: 2, Level: "high"}
	if err := f.client.Send(context.Background(), "ios", goodToken, m); err != nil {
		t.Fatal(err)
	}
	if got.Get("Apns-Collapse-Id") != "cluster1-cve" {
		t.Errorf("collapse id %q", got.Get("Apns-Collapse-Id"))
	}
	if string(body) != string(PayloadFor(m)) {
		t.Errorf("body %q", body)
	}
}

func TestSendStatusCollapseUnchanged(t *testing.T) {
	var got http.Header
	var body []byte
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		body, _ = io.ReadAll(r.Body)
	})
	m := deliver.Message{ClusterID: "cluster1", Status: "red", Details: "ZGV0YWls"}
	if err := f.client.Send(context.Background(), "ios", goodToken, m); err != nil {
		t.Fatal(err)
	}
	if got.Get("Apns-Collapse-Id") != "cluster1" {
		t.Errorf("collapse id %q", got.Get("Apns-Collapse-Id"))
	}
	want := `{"aps":{"alert":{"loc-key":"push.generic"},"mutable-content":1,"sound":"default"},"cid":"cluster1","st":"red","d":"ZGV0YWls"}`
	if string(body) != want {
		t.Errorf("body %s", body)
	}
}
