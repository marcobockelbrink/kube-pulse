// Package fcm delivers push messages to Android devices through Firebase
// Cloud Messaging (HTTP v1), authenticated with a service account via the
// OAuth 2.0 JWT bearer flow. Standard library only.
//
// Messages are data-only: the phone builds the visible text itself from
// the cluster ID, so Google sees no more than Apple does (cluster ID,
// status and the encrypted details blob).
package fcm

import (
	"bytes"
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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
)

const (
	defaultEndpoint = "https://fcm.googleapis.com"
	defaultTokenURL = "https://oauth2.googleapis.com/token"
	scope           = "https://www.googleapis.com/auth/firebase.messaging"
	assertionTTL    = time.Hour
	refreshMargin   = 5 * time.Minute
	maxResponse     = 64 << 10
	minTokenLen     = 100
	maxTokenLen     = 1024 // real tokens are ~160–200; keeps PUT bodies under 4 KB
)

// projectID: Google Cloud project IDs are 6–30 characters; checked so the
// ID can go into the URL path unescaped.
var projectID = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)

// Config configures a Client.
type Config struct {
	// CredentialsFile is the service-account JSON key of an account that
	// holds only the role "Firebase Cloud Messaging API Admin".
	CredentialsFile string
	HTTP            *http.Client     // default: 10 s timeout
	Now             func() time.Time // default: time.Now
	// Endpoint and TokenURL are for tests. The token_uri in the file must
	// equal TokenURL, so a doctored file cannot send the signed assertion
	// elsewhere.
	Endpoint, TokenURL string
}

// Client sends FCM messages. It is safe for concurrent use.
type Client struct {
	http     *http.Client
	now      func() time.Time
	endpoint string
	tokenURL string
	project  string
	email    string
	key      *rsa.PrivateKey

	mu      sync.Mutex // guards access and expires; held while fetching
	access  string
	expires time.Time
}

type serviceAccount struct {
	Type        string `json:"type"`
	ProjectID   string `json:"project_id"`
	PrivateKey  string `json:"private_key"`
	ClientEmail string `json:"client_email"`
	TokenURI    string `json:"token_uri"`
}

// New reads and checks the credentials. Errors never contain key material.
func New(cfg Config) (*Client, error) {
	if cfg.TokenURL == "" {
		cfg.TokenURL = defaultTokenURL
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = defaultEndpoint
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	raw, err := os.ReadFile(cfg.CredentialsFile)
	if err != nil {
		return nil, errors.New("fcm: credentials file not readable")
	}
	var sa serviceAccount
	if err := json.Unmarshal(raw, &sa); err != nil {
		return nil, errors.New("fcm: credentials file is not valid JSON")
	}
	switch {
	case sa.Type != "service_account":
		return nil, errors.New("fcm: credentials are not a service account key")
	case !projectID.MatchString(sa.ProjectID):
		return nil, errors.New("fcm: credentials have no valid project_id")
	case sa.ClientEmail == "":
		return nil, errors.New("fcm: credentials have no client_email")
	case sa.TokenURI != cfg.TokenURL:
		return nil, fmt.Errorf("fcm: credentials token_uri must be %s", cfg.TokenURL)
	}
	key, err := parseKey(sa.PrivateKey)
	if err != nil {
		return nil, err
	}
	return &Client{
		http: cfg.HTTP, now: cfg.Now, endpoint: strings.TrimRight(cfg.Endpoint, "/"),
		tokenURL: cfg.TokenURL, project: sa.ProjectID, email: sa.ClientEmail, key: key,
	}, nil
}

func parseKey(p string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(p))
	if block == nil {
		return nil, errors.New("fcm: credentials private_key is not PEM")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("fcm: credentials private_key is not PKCS#8")
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("fcm: credentials private_key is not RSA")
	}
	return rk, nil
}

// ValidToken reports whether s looks like an FCM registration token.
func ValidToken(s string) bool {
	if len(s) < minTokenLen || len(s) > maxTokenLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-', c == ':':
		default:
			return false
		}
	}
	return true
}

type androidConfig struct {
	Priority    string `json:"priority"`
	CollapseKey string `json:"collapse_key"`
	TTL         string `json:"ttl"`
}

type message struct {
	Token   string            `json:"token"`
	Data    map[string]string `json:"data"`
	Android androidConfig     `json:"android"`
}

// Send delivers m to one Android device as a data-only message, collapsed
// per cluster. Errors never contain the device token or access token.
func (c *Client) Send(ctx context.Context, platform, token string, m deliver.Message) error {
	if platform != "android" {
		return fmt.Errorf("%w: unsupported platform", deliver.ErrRejected)
	}
	if !ValidToken(token) {
		return fmt.Errorf("%w: malformed FCM token", deliver.ErrBadToken)
	}
	data := map[string]string{"cid": m.ClusterID, "st": m.Status}
	if m.Details != "" {
		data["d"] = m.Details
	}
	body, err := json.Marshal(struct {
		Message message `json:"message"`
	}{message{Token: token, Data: data, Android: androidConfig{"HIGH", m.ClusterID, "3600s"}}})
	if err != nil {
		return fmt.Errorf("%w: encode message", deliver.ErrRejected)
	}
	access, err := c.accessToken(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.endpoint+"/v1/projects/"+c.project+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: build request", deliver.ErrRejected)
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: request failed", deliver.ErrUnavailable)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	code := fcmErrorCode(b)
	wrap := func(e error) error { return fmt.Errorf("%w: status %d %s", e, resp.StatusCode, code) }
	switch {
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusBadRequest:
		return wrap(deliver.ErrBadToken) // UNREGISTERED, INVALID_ARGUMENT (token)
	case resp.StatusCode == http.StatusForbidden && code == "SENDER_ID_MISMATCH":
		return wrap(deliver.ErrBadToken) // token belongs to another project
	case resp.StatusCode == http.StatusUnauthorized:
		c.dropToken(access) // expired or revoked access token: fetch a new one
		return wrap(deliver.ErrUnavailable)
	case resp.StatusCode == http.StatusForbidden:
		return wrap(deliver.ErrConfig) // missing role, API disabled
	case resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode >= 500:
		return wrap(deliver.ErrUnavailable)
	default:
		return wrap(deliver.ErrRejected)
	}
}

// fcmErrorCode extracts the FcmError code (or the gRPC status) from a
// Google error body; only known-safe characters are kept.
func fcmErrorCode(b []byte) string {
	var e struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				Type      string `json:"@type"`
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &e) != nil {
		return ""
	}
	code := e.Error.Status
	for _, d := range e.Error.Details {
		if strings.HasSuffix(d.Type, "google.firebase.fcm.v1.FcmError") && d.ErrorCode != "" {
			code = d.ErrorCode
		}
	}
	if len(code) > 40 || strings.Trim(code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ_") != "" {
		return ""
	}
	return code
}

// accessToken returns a cached OAuth token or fetches a new one. The lock
// is held during the fetch, so concurrent senders wait for one request.
func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.access != "" && now.Before(c.expires.Add(-refreshMargin)) {
		return c.access, nil
	}
	assertion, err := c.assertion(now)
	if err != nil {
		return "", fmt.Errorf("%w: sign assertion", deliver.ErrConfig)
	}
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("%w: build token request", deliver.ErrUnavailable)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: token request failed", deliver.ErrUnavailable)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	switch {
	case resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode >= 500:
		return "", fmt.Errorf("%w: token endpoint status %d", deliver.ErrUnavailable, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		// invalid_grant and friends: key deleted, account disabled, clock.
		return "", fmt.Errorf("%w: token endpoint status %d", deliver.ErrConfig, resp.StatusCode)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(b, &tok); err != nil || tok.AccessToken == "" || tok.ExpiresIn <= 0 {
		return "", fmt.Errorf("%w: malformed token response", deliver.ErrUnavailable)
	}
	c.access = tok.AccessToken
	c.expires = now.Add(time.Duration(tok.ExpiresIn) * time.Second)
	return c.access, nil
}

func (c *Client) dropToken(used string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.access == used {
		c.access = ""
	}
}

func (c *Client) assertion(now time.Time) (string, error) {
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{
		"iss":   c.email,
		"scope": scope,
		"aud":   c.tokenURL,
		"iat":   now.Unix(),
		"exp":   now.Add(assertionTTL).Unix(),
	})
	if err != nil {
		return "", err
	}
	input := header + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, c.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return input + "." + enc.EncodeToString(sig), nil
}

var _ deliver.Sender = (*Client)(nil)
