// Package apns delivers push notifications through Apple's token-based
// (JWT, ES256) HTTP/2 provider API using only the standard library.
package apns

import (
	"bytes"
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
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
)

// Errors are the platform-neutral ones from package deliver, so the
// notifier handles APNs and FCM alike.
var (
	ErrBadToken    = deliver.ErrBadToken
	ErrRejected    = deliver.ErrRejected
	ErrUnavailable = deliver.ErrUnavailable
	ErrConfig      = deliver.ErrConfig
)

// configReasons are 400 reasons caused by the relay's setup, not by the message.
var configReasons = map[string]bool{"BadTopic": true, "TopicDisallowed": true, "MissingTopic": true}

// providerTokenReasons are 403 reasons fixed by minting a new JWT.
var providerTokenReasons = map[string]bool{"ExpiredProviderToken": true, "InvalidProviderToken": true}

const (
	defaultBaseURL = "https://api.push.apple.com"
	jwtMaxAge      = 50 * time.Minute
	maxTokenLen    = 200
	maxBody        = 4096
)

// Config configures a Client.
type Config struct {
	KeyFile string // Apple .p8 file (PKCS#8 PEM, P-256)
	KeyID   string
	TeamID  string
	Topic   string
	BaseURL string // default https://api.push.apple.com
	HTTP    *http.Client
	Now     func() time.Time
}

// Client is a concurrency-safe APNs sender.
type Client struct {
	key     *ecdsa.PrivateKey
	keyID   string
	teamID  string
	topic   string
	baseURL string
	http    *http.Client
	now     func() time.Time

	mu       sync.Mutex
	jwt      string
	jwtIssue time.Time
}

// New reads the signing key and validates the configuration.
func New(cfg Config) (*Client, error) {
	if cfg.KeyFile == "" || cfg.KeyID == "" || cfg.TeamID == "" || cfg.Topic == "" {
		return nil, errors.New("apns: key file, key id, team id and topic are required")
	}
	raw, err := os.ReadFile(cfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("apns: read key file: %w", err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("apns: key file is not PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("apns: key is not valid PKCS#8")
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("apns: key must be an ECDSA P-256 key")
	}
	c := &Client{
		key: key, keyID: cfg.KeyID, teamID: cfg.TeamID, topic: cfg.Topic,
		baseURL: strings.TrimRight(cfg.BaseURL, "/"), http: cfg.HTTP, now: cfg.Now,
	}
	if c.baseURL == "" {
		c.baseURL = defaultBaseURL
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: 15 * time.Second}
	}
	if c.now == nil {
		c.now = time.Now
	}
	return c, nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// providerToken returns the cached JWT, minting a new one when older than 50 min.
func (c *Client) providerToken() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.jwt != "" && now.Sub(c.jwtIssue) < jwtMaxAge {
		return c.jwt, nil
	}
	hdr, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": c.keyID})
	cl, _ := json.Marshal(map[string]any{"iss": c.teamID, "iat": now.Unix()})
	signing := b64(hdr) + "." + b64(cl)
	sum := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, c.key, sum[:])
	if err != nil {
		return "", fmt.Errorf("apns: sign: %w", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	c.jwt, c.jwtIssue = signing+"."+b64(sig), now
	return c.jwt, nil
}

// dropToken forgets the cached JWT, but only if it is still the one that
// failed: a concurrent request may already have minted a fresh one.
func (c *Client) dropToken(used string) {
	c.mu.Lock()
	if c.jwt == used {
		c.jwt = ""
	}
	c.mu.Unlock()
}

func isHex(s string) bool {
	if s == "" || len(s) > maxTokenLen {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

// Send delivers m to a device as an alert payload, collapsed per cluster.
// Only platform "ios" is supported; any other value returns ErrRejected. A
// non-hex token returns ErrBadToken without any request. Errors never
// contain the device token or the JWT.
func (c *Client) Send(ctx context.Context, platform, token string, m deliver.Message) error {
	if platform != "ios" {
		return fmt.Errorf("%w: unsupported platform", ErrRejected)
	}
	if !isHex(token) {
		return fmt.Errorf("%w: token is not hex", ErrBadToken)
	}
	payload, collapseID := PayloadFor(m), deliver.CollapseID(m)
	jwt, err := c.providerToken()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/3/device/"+token, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("%w: build request", ErrRejected)
	}
	req.Header.Set("authorization", "bearer "+jwt)
	req.Header.Set("apns-topic", c.topic)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-priority", "10")
	if collapseID != "" {
		req.Header.Set("apns-collapse-id", collapseID)
	}
	req.Header.Set("content-type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		// url.Error embeds the URL (with the token); report only the cause kind.
		return fmt.Errorf("%w: request failed", ErrUnavailable)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var r struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(body, &r)
	reason := r.Reason
	if len(reason) > 64 {
		reason = reason[:64]
	}
	wrap := func(e error) error { return fmt.Errorf("%w: status %d %s", e, resp.StatusCode, reason) }

	switch {
	case resp.StatusCode == 410,
		resp.StatusCode == 400 && (reason == "BadDeviceToken" || reason == "DeviceTokenNotForTopic"):
		return wrap(ErrBadToken)
	case resp.StatusCode == 403 && providerTokenReasons[reason]:
		c.dropToken(jwt)
		return wrap(ErrUnavailable)
	case resp.StatusCode == 403, resp.StatusCode == 400 && configReasons[reason]:
		return wrap(ErrConfig)
	case resp.StatusCode == 429, resp.StatusCode >= 500:
		return wrap(ErrUnavailable)
	default:
		return wrap(ErrRejected)
	}
}

// Payload builds the alert payload of a status message. The app's
// notification service extension replaces the fallback text; details
// ("d") is sent only if set.
func Payload(clusterID, status, details string) []byte {
	return payload(clusterID, status, details, "push.generic", "", 0, "")
}

// PayloadFor builds the alert payload of m. Status messages are exactly
// Payload; notices (m.Kind set) use loc-key "push.notice" and add the kind
// ("k"), count ("n") and highest level ("lvl").
func PayloadFor(m deliver.Message) []byte {
	if m.Kind == "" {
		return Payload(m.ClusterID, m.Status, m.Details)
	}
	return payload(m.ClusterID, m.Status, m.Details, "push.notice", m.Kind, m.Count, m.Level)
}

func payload(clusterID, status, details, locKey, kind string, count int, level string) []byte {
	type alert struct {
		LocKey string `json:"loc-key"`
	}
	type aps struct {
		Alert   alert  `json:"alert"`
		Mutable int    `json:"mutable-content"`
		Sound   string `json:"sound"`
	}
	p := struct {
		APS aps    `json:"aps"`
		CID string `json:"cid"`
		ST  string `json:"st"`
		K   string `json:"k,omitempty"`
		N   int    `json:"n,omitempty"`
		Lvl string `json:"lvl,omitempty"`
		D   string `json:"d,omitempty"`
	}{aps{alert{locKey}, 1, "default"}, clusterID, status, kind, count, level, details}
	b, _ := json.Marshal(p)
	return b
}

var _ deliver.Sender = (*Client)(nil)
