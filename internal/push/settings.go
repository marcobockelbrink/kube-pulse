package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

// SettingsConfig configures a SettingsClient.
type SettingsConfig struct {
	RelayURL  string
	ClusterID string
	// Report is the report key that signs the requests.
	Report [32]byte
	// Client is copied like the reporter's: 10 s timeout, no redirects.
	Client *http.Client
	Now    func() time.Time
}

// SettingsClient talks to the settings route of the relay. Requests are
// signed like the status report. The relay accepts each signature once, so
// the timestamps of requests with the same method and path never repeat.
type SettingsClient struct {
	cfg    SettingsConfig
	client *http.Client

	mu     sync.Mutex
	lastTS map[string]int64 // method + path -> last timestamp used
}

// ErrSettingsNotFound: nothing stored, unknown cluster or an older relay (404).
var ErrSettingsNotFound = errors.New("push: no settings at the relay")

// ErrSettingsNotModified: the stored version is the one the caller knows (304).
var ErrSettingsNotModified = errors.New("push: settings not modified")

// ErrSettingsReplayed: the relay has seen this signature before (409 "replayed").
var ErrSettingsReplayed = errors.New("push: relay saw the signature before")

// MaxSettingsVersion is the highest version the relay takes (2^53).
const MaxSettingsVersion int64 = 1 << 53

// SettingsConflict: the relay holds a version at least as high (409).
type SettingsConflict struct{ Version int64 }

func (e *SettingsConflict) Error() string {
	return "push: relay holds settings version " + strconv.FormatInt(e.Version, 10)
}

// NewSettingsClient creates a SettingsClient. It opens no connection.
func NewSettingsClient(cfg SettingsConfig) *SettingsClient {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	var c http.Client
	if cfg.Client != nil {
		c = *cfg.Client
	} else {
		c.Transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	if c.Timeout == 0 {
		c.Timeout = requestTimeout
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &SettingsClient{cfg: cfg, client: &c, lastTS: map[string]int64{}}
}

// Put stores blob as version. *SettingsConflict if the relay holds a version
// at least as high; ErrSettingsNotFound on 404 (older relay, unknown cluster).
func (c *SettingsClient) Put(ctx context.Context, version int64, blob string) error {
	body, err := json.Marshal(struct {
		Version int64  `json:"version"`
		Blob    string `json:"blob"`
	}{version, blob})
	if err != nil {
		return err
	}
	resp, b, err := c.do(ctx, http.MethodPut, body, 0)
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusNotFound:
		return ErrSettingsNotFound
	case resp.StatusCode == http.StatusConflict:
		// 409 has two causes; the error code decides, not the status.
		var p struct {
			Error   string `json:"error"`
			Version int64  `json:"version"`
		}
		if json.Unmarshal(b, &p) != nil {
			return httpError{code: resp.StatusCode}
		}
		switch {
		case p.Error == "conflict" && p.Version > MaxSettingsVersion:
			return errors.New("push: relay reports a settings version above the limit")
		case p.Error == "conflict" && p.Version >= 1:
			return &SettingsConflict{Version: p.Version}
		case p.Error == "replayed":
			return ErrSettingsReplayed
		}
		return httpError{code: resp.StatusCode}
	}
	return httpError{code: resp.StatusCode}
}

// Get fetches the stored settings; known is the version the caller already
// has (0 = none), sent as If-None-Match. ErrSettingsNotModified on 304,
// ErrSettingsNotFound on 404. If another replica asked with the same timestamp
// (a GET has no body, so both carry the same signature), it asks once more:
// nextTS moves the timestamp on. ErrSettingsReplayed if that is refused too.
func (c *SettingsClient) Get(ctx context.Context, known int64) (int64, string, error) {
	v, blob, err := c.get(ctx, known)
	if errors.Is(err, ErrSettingsReplayed) {
		return c.get(ctx, known)
	}
	return v, blob, err
}

func (c *SettingsClient) get(ctx context.Context, known int64) (int64, string, error) {
	resp, b, err := c.do(ctx, http.MethodGet, nil, known)
	if err != nil {
		return 0, "", err
	}
	switch {
	case resp.StatusCode == http.StatusNotModified:
		return 0, "", ErrSettingsNotModified
	case resp.StatusCode == http.StatusNotFound:
		return 0, "", ErrSettingsNotFound
	case resp.StatusCode == http.StatusConflict:
		var p struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &p) == nil && p.Error == "replayed" {
			return 0, "", ErrSettingsReplayed
		}
		return 0, "", httpError{code: resp.StatusCode}
	case resp.StatusCode != http.StatusOK:
		return 0, "", httpError{code: resp.StatusCode}
	}
	var out struct {
		Version int64  `json:"version"`
		Blob    string `json:"blob"`
	}
	if err := json.Unmarshal(b, &out); err != nil || out.Version < 1 || out.Version > MaxSettingsVersion || out.Blob == "" {
		return 0, "", errors.New("push: settings answer not understood")
	}
	return out.Version, out.Blob, nil
}

// maxTSAhead is how far a bumped GET timestamp may run ahead of the clock.
const maxTSAhead = 60

// nextTS returns the timestamp of a request. A PUT carries the wall clock: its
// body is unique (the sealed blob holds a random nonce), so its signature is
// too. A GET has no body; its timestamp is bumped past the last one used for
// the same method and path, but never more than maxTSAhead seconds ahead of
// the clock (error: this GET is skipped).
func (c *SettingsClient) nextTS(key string, bump bool) (int64, error) {
	now := c.cfg.Now().Unix()
	if !bump {
		return now, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ts := now
	if last, ok := c.lastTS[key]; ok && ts <= last {
		ts = last + 1
	}
	if ts > now+maxTSAhead {
		return 0, errors.New("push: too many settings requests in this second")
	}
	c.lastTS[key] = ts
	return ts, nil
}

func (c *SettingsClient) do(ctx context.Context, method string, body []byte, known int64) (*http.Response, []byte, error) {
	u, err := url.JoinPath(c.cfg.RelayURL, "v1", "clusters", c.cfg.ClusterID, "settings")
	if err != nil {
		return nil, nil, fmt.Errorf("relay url: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("relay request: %w", err)
	}
	path := req.URL.EscapedPath()
	ts, err := c.nextTS(method+" "+path, method == http.MethodGet)
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if known > 0 {
		req.Header.Set("If-None-Match", `"`+strconv.FormatInt(known, 10)+`"`)
	}
	req.Header.Set(pushproto.HeaderTimestamp, strconv.FormatInt(ts, 10))
	req.Header.Set(pushproto.HeaderSignature, pushproto.Sign(c.cfg.Report[:], method, path, ts, body))
	resp, err := c.client.Do(req)
	if err != nil {
		// url.Error embeds the URL; keep only its cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	return resp, b, nil
}
