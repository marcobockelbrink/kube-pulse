package fcm

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
)

const project = "kube-puls"

var goodToken = "dKq3:APA91b" + strings.Repeat("Ab0_-", 30)

var (
	keyOnce sync.Once
	testKey *rsa.PrivateKey
)

func rsaKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	keyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		testKey = k
	})
	return testKey
}

func pemKey(t *testing.T, k *rsa.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func writeCreds(t *testing.T, fields map[string]string) string {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "fcm.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func creds(t *testing.T, tokenURL string) map[string]string {
	return map[string]string{
		"type":         "service_account",
		"project_id":   project,
		"private_key":  pemKey(t, rsaKey(t)),
		"client_email": "kube-puls-relay@kube-puls.iam.gserviceaccount.com",
		"token_uri":    tokenURL,
	}
}

// fixture is a fake Google: /token issues access tokens, the FCM path
// answers with send.
type fixture struct {
	client      *Client
	clock       *time.Time
	tokenCalls  atomic.Int32
	expiresIn   int
	assertion   string
	send        func(w http.ResponseWriter, r *http.Request)
	lastBody    []byte
	lastAuth    string
	mu          sync.Mutex
	tokenStatus int
}

func setup(t *testing.T, send func(w http.ResponseWriter, r *http.Request)) *fixture {
	t.Helper()
	f := &fixture{expiresIn: 3600, send: send}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	f.clock = &now
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		f.tokenCalls.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			t.Errorf("grant_type %q", r.Form.Get("grant_type"))
		}
		f.mu.Lock()
		f.assertion = r.Form.Get("assertion")
		st := f.tokenStatus
		f.mu.Unlock()
		if st != 0 {
			w.WriteHeader(st)
			return
		}
		time.Sleep(20 * time.Millisecond) // concurrent senders overlap here
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ya29.token" + string(rune('0'+f.tokenCalls.Load())),
			"expires_in":   f.expiresIn,
			"token_type":   "Bearer",
		})
	})
	mux.HandleFunc("POST /v1/projects/"+project+"/messages:send", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.lastBody, f.lastAuth = b, r.Header.Get("Authorization")
		f.mu.Unlock()
		if f.send != nil {
			f.send(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"name":"projects/kube-puls/messages/1"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := New(Config{
		CredentialsFile: writeCreds(t, creds(t, srv.URL+"/token")),
		HTTP:            srv.Client(),
		Now:             func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return *f.clock },
		Endpoint:        srv.URL,
		TokenURL:        srv.URL + "/token",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.client = c
	return f
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	*f.clock = f.clock.Add(d)
}

func googleError(status int, grpcStatus, fcmCode string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		details := []map[string]string{}
		if fcmCode != "" {
			details = append(details, map[string]string{
				"@type": "type.googleapis.com/google.firebase.fcm.v1.FcmError", "errorCode": fcmCode,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
			"code": status, "message": "x", "status": grpcStatus, "details": details,
		}})
	}
}

func TestSendBuildsDataOnlyMessage(t *testing.T) {
	f := setup(t, nil)
	cid := "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		details string
		want    string
	}{
		{"ZGV0YWls", `{"message":{"token":"` + goodToken + `","data":{"cid":"` + cid + `","d":"ZGV0YWls","st":"red"},"android":{"priority":"HIGH","collapse_key":"` + cid + `","ttl":"3600s"}}}`},
		{"", `{"message":{"token":"` + goodToken + `","data":{"cid":"` + cid + `","st":"red"},"android":{"priority":"HIGH","collapse_key":"` + cid + `","ttl":"3600s"}}}`},
	} {
		err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: cid, Status: "red", Details: tc.details})
		if err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		got, auth := string(f.lastBody), f.lastAuth
		f.mu.Unlock()
		if got != tc.want {
			t.Errorf("body\n got %s\nwant %s", got, tc.want)
		}
		if auth != "Bearer ya29.token1" {
			t.Errorf("authorization %q", auth)
		}
	}
}

func TestAssertionIsRS256WithClaims(t *testing.T) {
	f := setup(t, nil)
	if err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c", Status: "red"}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	jwt := f.assertion
	f.mu.Unlock()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("assertion %q", jwt)
	}
	var hdr map[string]string
	hb, _ := base64.RawURLEncoding.DecodeString(parts[0])
	if err := json.Unmarshal(hb, &hdr); err != nil || hdr["alg"] != "RS256" || hdr["typ"] != "JWT" {
		t.Fatalf("header %s", hb)
	}
	var claims map[string]any
	cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
	if err := json.Unmarshal(cb, &claims); err != nil {
		t.Fatal(err)
	}
	iat := float64(f.clock.Unix())
	if claims["iss"] != "kube-puls-relay@kube-puls.iam.gserviceaccount.com" ||
		claims["scope"] != "https://www.googleapis.com/auth/firebase.messaging" ||
		!strings.HasSuffix(claims["aud"].(string), "/token") ||
		claims["iat"] != iat || claims["exp"] != iat+3600 {
		t.Fatalf("claims %v", claims)
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&rsaKey(t).PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("signature: %v", err)
	}
}

func TestAccessTokenCachedUntilNearExpiry(t *testing.T) {
	f := setup(t, nil)
	send := func() {
		t.Helper()
		if err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c", Status: "red"}); err != nil {
			t.Fatal(err)
		}
	}
	send()
	f.advance(54 * time.Minute)
	send()
	if n := f.tokenCalls.Load(); n != 1 {
		t.Fatalf("token calls after 54 min = %d, want 1", n)
	}
	f.advance(2 * time.Minute) // 56 min: within 5 min of expiry
	send()
	if n := f.tokenCalls.Load(); n != 2 {
		t.Fatalf("token calls after 56 min = %d, want 2", n)
	}
}

func TestConcurrentSendsFetchTokenOnce(t *testing.T) {
	f := setup(t, nil)
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c", Status: "red"}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := f.tokenCalls.Load(); n != 1 {
		t.Fatalf("token calls = %d, want 1", n)
	}
}

func TestUnauthorizedDropsCachedToken(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	f := setup(t, nil)
	f.send = func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			googleError(401, "UNAUTHENTICATED", "")(w, r)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}
	err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c", Status: "red"})
	if !errors.Is(err, deliver.ErrUnavailable) || errors.Is(err, deliver.ErrConfig) {
		t.Fatalf("401: got %v, want ErrUnavailable (retry with a new token)", err)
	}
	fail.Store(false)
	if err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c", Status: "red"}); err != nil {
		t.Fatal(err)
	}
	if n := f.tokenCalls.Load(); n != 2 {
		t.Fatalf("token calls = %d, want 2 (cached token dropped after 401)", n)
	}
}

func TestTokenEndpointRefusalIsConfig(t *testing.T) {
	f := setup(t, nil)
	f.mu.Lock()
	f.tokenStatus = 400 // e.g. invalid_grant: key revoked or deleted
	f.mu.Unlock()
	err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c", Status: "red"})
	if !errors.Is(err, deliver.ErrConfig) {
		t.Fatalf("got %v, want ErrConfig", err)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		status         int
		grpc, fcm      string
		want           error
		config, badTok bool
	}{
		{404, "NOT_FOUND", "UNREGISTERED", deliver.ErrBadToken, false, true},
		{400, "INVALID_ARGUMENT", "INVALID_ARGUMENT", deliver.ErrBadToken, false, true},
		// Falsches Projekt im Relay sieht genauso aus: nicht löschen, Betreiber warnen.
		{403, "PERMISSION_DENIED", "SENDER_ID_MISMATCH", deliver.ErrConfig, true, false},
		// Ohne FCM-Fehlercode ist die Ursache unklar: nie löschen.
		{404, "NOT_FOUND", "", deliver.ErrUnavailable, false, false},
		{400, "INVALID_ARGUMENT", "", deliver.ErrRejected, false, false},
		{400, "FAILED_PRECONDITION", "", deliver.ErrRejected, false, false},
		{403, "PERMISSION_DENIED", "", deliver.ErrConfig, true, false},
		{403, "PERMISSION_DENIED", "THIRD_PARTY_AUTH_ERROR", deliver.ErrConfig, true, false},
		{429, "RESOURCE_EXHAUSTED", "QUOTA_EXCEEDED", deliver.ErrUnavailable, false, false},
		{500, "INTERNAL", "INTERNAL", deliver.ErrUnavailable, false, false},
		{503, "UNAVAILABLE", "UNAVAILABLE", deliver.ErrUnavailable, false, false},
	}
	for _, c := range cases {
		f := setup(t, googleError(c.status, c.grpc, c.fcm))
		err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c", Status: "red"})
		if !errors.Is(err, c.want) || errors.Is(err, deliver.ErrConfig) != c.config || errors.Is(err, deliver.ErrBadToken) != c.badTok {
			t.Errorf("%d %s: got %v, want %v", c.status, c.fcm, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), goodToken) {
			t.Errorf("error leaks device token: %v", err)
		}
	}
}

func TestNonGoogleErrorBodyNeverDeletes(t *testing.T) {
	for _, status := range []int{400, 404} {
		f := setup(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "<html>Not Found</html>")
		})
		err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c", Status: "red"})
		if err == nil || errors.Is(err, deliver.ErrBadToken) {
			t.Errorf("%d with HTML body: got %v, must not be ErrBadToken", status, err)
		}
	}
}

func TestTokenFailureIsCachedBriefly(t *testing.T) {
	f := setup(t, nil)
	f.mu.Lock()
	f.tokenStatus = 500
	f.mu.Unlock()
	send := func() error {
		return f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c", Status: "red"})
	}
	if err := send(); !errors.Is(err, deliver.ErrUnavailable) {
		t.Fatalf("first: %v", err)
	}
	if err := send(); !errors.Is(err, deliver.ErrUnavailable) {
		t.Fatalf("second: %v", err)
	}
	if n := f.tokenCalls.Load(); n != 1 {
		t.Fatalf("token calls within 30 s = %d, want 1", n)
	}
	f.mu.Lock()
	f.tokenStatus = 0
	f.mu.Unlock()
	f.advance(31 * time.Second)
	if err := send(); err != nil {
		t.Fatalf("after 31 s: %v", err)
	}
	if n := f.tokenCalls.Load(); n != 2 {
		t.Fatalf("token calls = %d, want 2", n)
	}
}

func TestNetworkErrorIsUnavailable(t *testing.T) {
	f := setup(t, nil)
	f.client.endpoint = "http://127.0.0.1:1" // nothing listens
	err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c", Status: "red"})
	if !errors.Is(err, deliver.ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), goodToken) {
		t.Fatalf("error leaks device token: %v", err)
	}
}

func TestLargeResponseIsBounded(t *testing.T) {
	f := setup(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		_, _ = io.WriteString(w, strings.Repeat("x", 10<<20))
	})
	err := f.client.Send(context.Background(), "android", goodToken, deliver.Message{ClusterID: "c", Status: "red"})
	if !errors.Is(err, deliver.ErrUnavailable) || len(err.Error()) > 300 {
		t.Fatalf("got %d-byte error %.80q", len(err.Error()), err)
	}
}

func TestRejectsWithoutRequest(t *testing.T) {
	f := setup(t, nil)
	if err := f.client.Send(context.Background(), "ios", goodToken, deliver.Message{}); !errors.Is(err, deliver.ErrRejected) {
		t.Errorf("ios platform: got %v, want ErrRejected", err)
	}
	if err := f.client.Send(context.Background(), "android", "bad token!", deliver.Message{}); !errors.Is(err, deliver.ErrBadToken) {
		t.Errorf("bad token: got %v, want ErrBadToken", err)
	}
	if n := f.tokenCalls.Load(); n != 0 {
		t.Errorf("token calls = %d, want 0", n)
	}
}

func TestNewRejectsBadCredentials(t *testing.T) {
	const tokenURL = "https://oauth2.googleapis.com/token"
	mutate := func(k, v string) string {
		c := creds(t, tokenURL)
		if v == "" {
			delete(c, k)
		} else {
			c[k] = v
		}
		return writeCreds(t, c)
	}
	cases := map[string]string{
		"wrong type":       mutate("type", "authorized_user"),
		"no project":       mutate("project_id", ""),
		"bad project":      mutate("project_id", "../../evil"),
		"no email":         mutate("client_email", ""),
		"broken key":       mutate("private_key", pemArmor("PRIVATE KEY", "AAAA")),
		"foreign tokenuri": mutate("token_uri", "https://evil.example/token"),
		"missing file":     filepath.Join(t.TempDir(), "nope.json"),
	}
	for name, path := range cases {
		_, err := New(Config{CredentialsFile: path})
		if err == nil {
			t.Errorf("%s: New accepted it", name)
			continue
		}
		if strings.Contains(err.Error(), "PRIVATE KEY") || strings.Contains(err.Error(), "AAAA") {
			t.Errorf("%s: error leaks key material: %v", name, err)
		}
	}
	if _, err := New(Config{CredentialsFile: writeCreds(t, creds(t, tokenURL))}); err != nil {
		t.Fatalf("valid credentials rejected: %v", err)
	}
}

func TestNewRejectsECKey(t *testing.T) {
	c := creds(t, "https://oauth2.googleapis.com/token")
	c["private_key"] = pemArmor("EC PRIVATE KEY", "MHcCAQEEIA==")
	if _, err := New(Config{CredentialsFile: writeCreds(t, c)}); err == nil {
		t.Fatal("non-RSA key accepted")
	}
}

func TestValidToken(t *testing.T) {
	valid := []string{goodToken, strings.Repeat("a", 100), strings.Repeat("A:_-9", 204)}
	invalid := []string{"", strings.Repeat("a", 99), strings.Repeat("a", 1025), goodToken + " ", goodToken + "/", goodToken + "ä", goodToken + "\n"}
	for _, s := range valid {
		if !ValidToken(s) {
			t.Errorf("ValidToken(%.20q…) = false", s)
		}
	}
	for _, s := range invalid {
		if ValidToken(s) {
			t.Errorf("ValidToken(%.20q…) = true", s)
		}
	}
}

// pemArmor builds a fake PEM block (split so secret scanners do not flag
// these obviously broken test keys).
func pemArmor(kind, body string) string {
	return "-----" + "BEGIN " + kind + "-----\n" + body + "\n-----" + "END " + kind + "-----\n"
}

func TestSendNoticeData(t *testing.T) {
	f := setup(t, nil)
	cid := "0123456789abcdef0123456789abcdef"
	m := deliver.Message{ClusterID: cid, Status: "notice_new", Kind: "cve", Count: 3, Level: "high"}
	if err := f.client.Send(context.Background(), "android", goodToken, m); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	got := string(f.lastBody)
	f.mu.Unlock()
	want := `{"message":{"token":"` + goodToken + `","data":{"cid":"` + cid + `","k":"cve","lvl":"high","n":"3","st":"notice_new"},"android":{"priority":"HIGH","collapse_key":"` + cid + `-cve","ttl":"3600s"}}}`
	if got != want {
		t.Errorf("body\n got %s\nwant %s", got, want)
	}
	m.Count, m.Details = 1, "ZGV0YWls"
	if err := f.client.Send(context.Background(), "android", goodToken, m); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	got = string(f.lastBody)
	f.mu.Unlock()
	if !strings.Contains(got, `"d":"ZGV0YWls"`) || !strings.Contains(got, `"n":"1"`) {
		t.Errorf("single notice body %s", got)
	}
}

func TestSendNoticeCollapseKey(t *testing.T) {
	f := setup(t, nil)
	cid := "0123456789abcdef0123456789abcdef"
	send := func(m deliver.Message) string {
		if err := f.client.Send(context.Background(), "android", goodToken, m); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		var b struct {
			Message struct {
				Android struct {
					CollapseKey string `json:"collapse_key"`
				} `json:"android"`
			} `json:"message"`
		}
		if err := json.Unmarshal(f.lastBody, &b); err != nil {
			t.Fatal(err)
		}
		return b.Message.Android.CollapseKey
	}
	if k := send(deliver.Message{ClusterID: cid, Status: "notice_resolved", Kind: "cve", Count: 1}); k != cid+"-cve" {
		t.Errorf("notice collapse key %q", k)
	}
	if k := send(deliver.Message{ClusterID: cid, Status: "red"}); k != cid {
		t.Errorf("status collapse key %q", k)
	}
}
