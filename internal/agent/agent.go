// Package agent implements the kube-pulse agent lifecycle.
package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/certs"
	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/enroll"
	"github.com/kubemobadmin/kube-pulse/internal/i18n"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
	"github.com/kubemobadmin/kube-pulse/internal/kube"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/push"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/server"
)

// Agent is the kube-pulse agent. Every replica collects the pulse into its
// own latest-pulse store and serves the gRPC API from it.
type Agent struct {
	cfg    config.Config
	logger *slog.Logger
	tr     *i18n.Translator
	store  *pulse.Store

	usageFailed atomic.Bool // last state of the node metrics, see logUsage

	// Rollout clock for the agent's lifetime (StatefulSet/DaemonSet wait
	// times across rounds) and the last state of the rollout lists, see
	// logRollouts; only touched by collect.
	rollouts       *pulse.RolloutClock
	rolloutsFailed bool
	// Node tracker for the agent's lifetime, fed by a node watch (see
	// watchNodes); created before the first round, read by collect.
	nodes *pulse.NodeTracker

	mu sync.RWMutex         // guards cs (read by the gRPC server goroutine)
	cs kubernetes.Interface // nil until the first successful connect

	oidcClient *http.Client // HTTP client for OIDC discovery/JWKS (nil = default)

	dyn dynamic.Interface // test override for the invitation client (nil = from kubeconfig/in-cluster)

	inviteWarnGrace, inviteWarnEvery time.Duration // unreadable-invitations warning; 0 = defaults

	settingsWait    time.Duration // bound of the wait for the first settings sync before the first round; 0 = default
	revocationsWait time.Duration // bound of the startup wait for the first revocation list; 0 = default

	reporter    *push.Reporter           // nil while push is off
	settings    atomic.Pointer[Settings] // per-cluster grace periods; set by Run before the first round
	cve         *cveTracker              // CVE list from the relay; nil while push is off
	releases    *releaseTracker          // Kubernetes releases from the relay; nil while push is off
	cveEvery    time.Duration            // test override for the CVE list interval (0 = cveFetchEvery)
	relayClient *http.Client             // test override for the relay HTTP client (nil = system roots)

	clock func() time.Time // test override for the clock of invite authentication and RenewDevice (nil = time.Now)

	apiTimeout   time.Duration // per-call limit for pulse and peer lookups; 0 = max(minAPITimeout, 2/3 pulse interval)
	peersFailing bool          // last sibling lookup failed; only touched by collect

	// Certificate check of the core certificates; nil until Run has started
	// it (or when its client could not be built). Own goroutine, see certTracker.
	certs *certTracker

	// Cached API-server version for the CVE check; only touched by collect.
	serverVersion        string
	serverVersionAt      time.Time // last query (also a failed one); zero = never
	serverVersionFailing bool
}

// clientset returns the current Kubernetes client (nil while disconnected).
func (a *Agent) clientset() kubernetes.Interface {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cs
}

func (a *Agent) setClientset(cs kubernetes.Interface) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cs = cs
}

// New creates an Agent from the given configuration.
func New(cfg config.Config) (*Agent, error) {
	tr, err := i18n.New(cfg.Lang)
	if err != nil {
		return nil, err
	}
	return &Agent{
		cfg:    cfg,
		logger: newLogger(cfg.LogLevel),
		tr:     tr,
		store:  &pulse.Store{},
	}, nil
}

// Run starts the agent and blocks until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	a.logger.Info(a.tr.T("agent.starting"),
		slog.Duration("pulse_interval", a.cfg.PulseInterval),
		slog.String("kubeconfig", a.cfg.Kubeconfig),
		slog.String("grpc_addr", a.cfg.GRPCAddr),
		slog.String("lang", a.tr.Lang()),
		slog.String("tls_cert", a.cfg.TLSCert),
		slog.String("client_ca", a.cfg.ClientCA),
		slog.String("oidc_config", a.cfg.OIDCConfig),
	)

	// Security material is mandatory: without server certificate, client CA
	// and OIDC issuers the agent refuses to start (no plaintext mode). Only
	// with invitations enabled may the issuer list be empty.
	reloader, err := server.NewCertReloader(a.cfg.TLSCert, a.cfg.TLSKey, a.cfg.ClientCA, a.logger)
	if err != nil {
		return fmt.Errorf("TLS: %w", err)
	}
	issuers, err := auth.LoadIssuers(a.cfg.OIDCConfig, a.cfg.Invites)
	if err != nil {
		return err
	}
	oidcClient, err := a.httpClientForOIDC()
	if err != nil {
		return err
	}
	var signer *enroll.Signer
	if a.cfg.EnrollCACert != "" {
		if signer, err = enroll.LoadSigner(a.cfg.EnrollCACert, a.cfg.EnrollCAKey); err != nil {
			return err
		}
	} else {
		a.logger.Info("no enrollment CA configured, device enrollment listener disabled")
	}
	// Revocations of single device certificates are always on and live in
	// the agent's namespace; the chart always sets POD_NAMESPACE.
	if a.cfg.PodNamespace == "" {
		return fmt.Errorf("device revocations require the agent's namespace (POD_NAMESPACE)")
	}
	if a.cfg.Invites {
		// Config validation already requires the enrollment CA with invites.
		if signer == nil {
			return fmt.Errorf("invites require the enrollment CA (enroll-ca-cert, enroll-ca-key)")
		}
		if err := signer.PermitsInvites(); err != nil {
			return fmt.Errorf("invites: %w", err)
		}
	}

	pushInfo, reporter, err := a.setupPush()
	if err != nil {
		return err
	}
	if a.settings.Load() == nil { // push off: the settings live in this replica's memory
		a.settings.Store(NewSettings(SettingsConfig{Log: a.logger}))
	}

	// Bind the gRPC port first so a taken port fails the agent right away
	// instead of leaving it running without its API.
	lis, err := net.Listen("tcp", a.cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("gRPC listen on %s: %w", a.cfg.GRPCAddr, err)
	}
	var enrollLis net.Listener
	if signer != nil {
		if enrollLis, err = net.Listen("tcp", a.cfg.EnrollAddr); err != nil {
			_ = lis.Close()
			return fmt.Errorf("enroll listen on %s: %w", a.cfg.EnrollAddr, err)
		}
	}
	// Behind a reverse proxy: take the client address from its PROXY line
	// (both ports), before the limits per address and the audit log see it.
	if nets := a.cfg.ProxyNetworks(); len(nets) > 0 {
		lis = server.ProxyListener(lis, nets, a.logger)
		if enrollLis != nil {
			enrollLis = server.ProxyListener(enrollLis, nets, a.logger)
		}
		a.logger.Info("PROXY protocol required from trusted senders", slog.String("networks", a.cfg.ProxyProtocolFrom))
	}
	closeListeners := func() {
		_ = lis.Close()
		if enrollLis != nil {
			_ = enrollLis.Close()
		}
	}

	// connect to the API server (retry until connected or ctx done)
	for a.clientset() == nil {
		cs, err := kube.NewClientset(a.cfg.Kubeconfig)
		if err != nil {
			a.logger.Warn(a.tr.T("agent.client_missing"), slog.Any("error", err))
			select {
			case <-ctx.Done():
				closeListeners()
				return nil
			case <-time.After(a.cfg.PulseInterval):
				continue
			}
		}
		a.setClientset(cs)
		a.logger.Info(a.tr.T("agent.connected"))
	}

	// gRPC API is served on every replica, backed by the latest-pulse store.
	// If it stops with an error, the whole agent stops with that error.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	serveErr := make(chan error, 2)
	go reloader.Run(ctx, 30*time.Second)
	verifier := auth.NewVerifier(ctx, issuers, oidcClient)
	authorizer := auth.NewSARAuthorizer(a.clientset())
	// Invitations: one store per replica (its own watch), read by the pulse
	// API on every call of an invited device and by the redemption.
	var invites invite.Store
	if a.cfg.Invites {
		dyn := a.dyn
		if dyn == nil {
			if dyn, err = kube.NewDynamicClient(a.cfg.Kubeconfig); err != nil {
				closeListeners()
				return fmt.Errorf("invites: %w", err)
			}
		}
		invites = invite.NewStore(ctx, dyn, a.cfg.PodNamespace, time.Now)
	}
	var entries auth.DeviceEntries // stays a nil interface without invites
	if invites != nil {
		entries = invites
	}
	authn := auth.NewAuthenticator(verifier, authorizer, entries, a.clock)
	sec := server.Security{TLS: reloader.TLSConfig(), Auth: authn, Logger: a.logger, MaxConnsPerIP: a.cfg.MaxConnsPerIP,
		Streams: server.NewDeviceStreams()}
	// Revocations of single device certificates: always on, with or
	// without invitations (the chart always ships the CRD and the read
	// right). Only a positively absent CRD (helm upgrade does not install
	// CRDs) lets calls through unchecked; every other unknown state is
	// Unavailable (see auth.Authenticator.UseRevocations).
	rev, err := a.revocations(ctx)
	if err != nil {
		closeListeners()
		return err
	}
	authn.UseRevocations(rev)
	rev.OnRevoke(sec.EndSerial) // ends open streams of the serial at once
	go a.warnRevocationsUnreadable(ctx, rev)
	a.awaitRevocations(ctx, rev)
	srv := server.New(a.store, a.cfg.PulseInterval, pushInfo)
	srv.EnableSettings(a.settings.Load())
	if invites != nil {
		// Deleting a device's entry ends its open streams on this replica at
		// once, and so does a promoted renewal for the streams of the old
		// certificate; every replica has its own store and its own streams.
		invites.OnDelete(sec.EndDevice)
		invites.OnCertChange(sec.EndStaleStreams)
		// Invited devices renew their certificate on the pulse API (mTLS).
		srv.EnableRenew(server.Renewal{Signer: signer, Entries: invites, Logger: a.logger, Now: a.clock})
	}
	if enrollLis != nil {
		svc := enroll.NewService(verifier, authorizer, signer, a.logger, nil, a.cfg.EnrollRatePerIP)
		if invites != nil {
			svc.EnableInvites(invites)
			go a.warnInvitesUnreadable(ctx, invites)
			a.logger.Info("invitations enabled", slog.String("namespace", a.cfg.PodNamespace))
		}
		go func() {
			if err := server.ServeEnroll(ctx, enrollLis, svc, reloader.ServerOnlyTLSConfig(), server.EnrollOptions{MaxConnsPerIP: a.cfg.MaxConnsPerIP, Logger: a.logger}); err != nil {
				a.logger.Error("enrollment server stopped", slog.Any("error", err))
				serveErr <- err
				cancel()
			}
		}()
	}
	go func() {
		if err := server.Serve(ctx, lis, srv, sec); err != nil {
			a.logger.Error(a.tr.T("agent.grpc_stopped"), slog.Any("error", err))
			serveErr <- err
			cancel()
		}
	}()

	a.startCerts(ctx)

	if a.cfg.RelayURL != "" && a.cfg.PushKeyFile != "" {
		go a.settings.Load().Run(ctx) // start and after every report
	}

	if a.cve != nil {
		every := cveFetchEvery
		if a.cveEvery > 0 {
			every = a.cveEvery
		}
		go a.cve.Run(ctx, every)
		if a.releases != nil {
			go a.releases.Run(ctx, every)
		}
	}

	var reported chan struct{} // closed when the reporter has signed off
	if reporter != nil {
		a.reporter = reporter
		reported = make(chan struct{})
		go func() {
			defer close(reported)
			reporter.Run(ctx)
		}()
	}

	// Every replica collects on its own: the agent only reads, so there is
	// nothing that must happen exactly once (no leader election, ADR-001).
	if a.cfg.RelayURL != "" && a.cfg.PushKeyFile != "" {
		wait := a.settingsWait
		if wait <= 0 {
			wait = defaultSettingsWait
		}
		a.settings.Load().WaitFirstSync(ctx, wait)
	}
	a.watchNodes(ctx)
	a.pulseLoop(ctx)

	// Wait for the reporter's sign-off (bounded by its own timeout), so the
	// relay learns about the shutdown before the process exits.
	if reported != nil {
		<-reported
	}

	select {
	case err := <-serveErr:
		return fmt.Errorf("gRPC server: %w", err)
	default:
		a.logger.Info(a.tr.T("agent.shutdown"))
		return nil
	}
}

// startCerts starts the certificate check on its own goroutine. Without a
// usable connection configuration the check stays off and pulses carry no
// certificate state; the rest of the agent is not affected.
func (a *Agent) startCerts(ctx context.Context) {
	if a.certs == nil {
		mode := certs.KubeletMode(a.cfg.KubeletCerts)
		if mode == "" {
			mode = certs.KubeletOn
		}
		cfg, err := kube.RESTConfig(a.cfg.Kubeconfig)
		if err != nil {
			a.logger.Warn(a.tr.T("agent.certs_disabled"), slog.Any("error", err))
			return
		}
		cs := a.clientset()
		// The reader asks the tracker's memory which sources it holds.
		var tr *certTracker
		r, err := certReaderFor(cfg, cs, func(kind string) []certs.Source { return tr.mem.Known(kind) }, mode, a.logger)
		if err != nil {
			a.logger.Warn(a.tr.T("agent.certs_disabled"), slog.Any("error", err))
			return
		}
		tr = newCertTracker(cs, r, mode, a.logger)
		a.certs = tr
	}
	go a.certs.Run(ctx)
}

// revocations starts the revocation store over the agent's namespace.
func (a *Agent) revocations(ctx context.Context) (invite.Revocations, error) {
	dyn := a.dyn
	if dyn == nil {
		var err error
		if dyn, err = kube.NewDynamicClient(a.cfg.Kubeconfig); err != nil {
			return nil, fmt.Errorf("device revocations: %w", err)
		}
	}
	return invite.NewRevocations(ctx, dyn, a.cfg.PodNamespace, time.Now), nil
}

// defaultRevocationsWait bounds the startup wait for the first revocation
// list, so a slow or failing API does not keep the agent from serving.
const defaultRevocationsWait = 5 * time.Second

// defaultSettingsWait bounds the wait for the first settings sync, so the
// first pulse round already runs with the stored grace periods.
const defaultSettingsWait = 3 * time.Second

// awaitRevocations waits until the revocation store's first list has an
// answer (loaded, or the CRD is absent), at most revocationsWait, so calls
// right after start are not refused needlessly. After the bound the agent
// serves anyway and answers Unavailable until the store is known.
func (a *Agent) awaitRevocations(ctx context.Context, rev invite.Revocations) {
	wait := a.revocationsWait
	if wait <= 0 {
		wait = defaultRevocationsWait
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := rev.Ready(time.Now()); err == nil || errors.Is(err, invite.ErrAbsent) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			a.logger.Warn("serving before device revocations are known; calls are refused as unavailable until they load",
				slog.String("namespace", a.cfg.PodNamespace))
			return
		case <-tick.C:
		}
	}
}

// Defaults for the unreadable-invitations warning.
const (
	inviteWarnGrace = 30 * time.Second
	inviteWarnEvery = 5 * time.Minute
)

// warnInvitesUnreadable logs a warning when the invitation store is not
// ready (never loaded, or disconnected too long): first after a grace
// period, then at most once per interval while it stays so. It carries no
// object data. It returns when ctx is done.
func (a *Agent) warnInvitesUnreadable(ctx context.Context, st invite.Store) {
	a.warnWhileUnready(ctx, st.Ready, func(error) {
		a.logger.Warn("invitations unavailable: Invitation resources cannot be read (is the Invitation CRD installed and the agent's Role present?)",
			slog.String("namespace", a.cfg.PodNamespace))
	})
}

// warnRevocationsUnreadable is the same warning for the revocation store,
// with its own text for each state: CRD absent (not enforced), never loaded
// otherwise or stale (every call refused).
func (a *Agent) warnRevocationsUnreadable(ctx context.Context, st invite.Revocations) {
	a.warnWhileUnready(ctx, st.Ready, func(err error) {
		ns := slog.String("namespace", a.cfg.PodNamespace)
		switch {
		case errors.Is(err, invite.ErrAbsent):
			a.logger.Warn("device revocations not enforced: the Revocation CRD is not installed (helm upgrade does not install CRDs; apply the chart's crds/); revocations apply once it is", ns)
		case errors.Is(err, invite.ErrNotLoaded):
			a.logger.Warn("device revocations unavailable: Revocation resources cannot be read (is the agent's Role present?); all calls are refused as unavailable until they load", ns)
		default:
			a.logger.Warn("device revocations unavailable: lost the Kubernetes API for more than 5 minutes; all calls are refused as unavailable until it reconnects", ns)
		}
	})
}

// warnWhileUnready calls warn when ready fails: first after a grace period,
// then at most once per interval while it stays so. It returns when ctx is
// done.
func (a *Agent) warnWhileUnready(ctx context.Context, ready func(time.Time) error, warn func(error)) {
	grace, every := a.inviteWarnGrace, a.inviteWarnEvery
	if grace <= 0 {
		grace = inviteWarnGrace
	}
	if every <= 0 {
		every = inviteWarnEvery
	}
	t := time.NewTimer(grace)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := ready(time.Now()); err != nil {
			warn(err)
		}
		t.Reset(every)
	}
}

// setupPush reads the push key and builds the reporter. Without push
// configuration it returns nils: no reporter, no HTTP client, no goroutine.
// An unreadable or invalid key is an error; neither key nor file content is
// ever put into it.
func (a *Agent) setupPush() (*server.PushInfo, *push.Reporter, error) {
	if a.cfg.PushKeyFile == "" || a.cfg.RelayURL == "" {
		return nil, nil, nil
	}
	raw, err := os.ReadFile(a.cfg.PushKeyFile)
	if err != nil {
		return nil, nil, fmt.Errorf("push-key-file: cannot read file")
	}
	pk, err := pushproto.ParsePushKey(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, nil, fmt.Errorf("push-key-file: invalid push key (want 64 hex characters)")
	}
	keys := pushproto.Derive(pk)
	id := pushproto.ClusterID(keys.Report, keys.Subscribe)
	host, err := os.Hostname() // pod name in Kubernetes
	if err != nil {
		a.logger.Warn("push: cannot determine hostname, replica id is derived from an empty name")
	}
	settings := NewSettings(SettingsConfig{
		Remote:      push.NewSettingsClient(push.SettingsConfig{RelayURL: a.cfg.RelayURL, ClusterID: id, Report: keys.Report, Client: a.relayClient}),
		SettingsKey: keys.Settings, ClusterID: id, Log: a.logger,
	})
	a.settings.Store(settings)
	rep := push.NewReporter(push.ReporterConfig{
		RelayURL:   a.cfg.RelayURL,
		ClusterID:  id,
		Keys:       keys,
		Replica:    push.Replica(host),
		Client:     a.relayClient,
		Log:        a.logger,
		OnReported: settings.Trigger, // settings of the other replicas follow every report
	})
	listURL, err := url.JoinPath(a.cfg.RelayURL, cveListPath)
	if err != nil {
		return nil, nil, fmt.Errorf("relay-url: %w", err)
	}
	releasesURL, err := url.JoinPath(a.cfg.RelayURL, releaseListPath)
	if err != nil {
		return nil, nil, fmt.Errorf("relay-url: %w", err)
	}
	a.cve = newCVETracker(listURL, a.relayClient, a.clock, a.logger)
	a.releases = newReleaseTracker(releasesURL, a.relayClient, a.clock, a.logger)
	return &server.PushInfo{RelayURL: a.cfg.RelayURL, ClusterID: id, Keys: keys}, rep, nil
}

// httpClientForOIDC returns the client for discovery/JWKS: a test override,
// a client trusting --oidc-ca, or nil (system CAs).
func (a *Agent) httpClientForOIDC() (*http.Client, error) {
	if a.oidcClient != nil || a.cfg.OIDCCA == "" {
		return a.oidcClient, nil
	}
	pemData, err := os.ReadFile(a.cfg.OIDCCA)
	if err != nil {
		return nil, fmt.Errorf("read oidc-ca: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemData) {
		return nil, fmt.Errorf("oidc-ca %s: no certificate found", a.cfg.OIDCCA)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: tr, Timeout: 15 * time.Second}, nil
}

// pulseLoop collects the pulse immediately and then on every tick until ctx
// is cancelled.
func (a *Agent) pulseLoop(ctx context.Context) {
	ticker := time.NewTicker(a.cfg.PulseInterval)
	defer ticker.Stop()

	a.collect(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.collect(ctx)
		}
	}
}

const minAPITimeout = 10 * time.Second

// callTimeout is the per-call limit for pulse and peer lookups.
func (a *Agent) callTimeout() time.Duration {
	if a.apiTimeout > 0 {
		return a.apiTimeout
	}
	return max(minAPITimeout, a.cfg.PulseInterval*2/3)
}

func (a *Agent) apiContext(ctx context.Context) (context.Context, context.CancelFunc) {
	d := a.callTimeout()
	return context.WithTimeout(ctx, d)
}

// logUsage reports a change in the availability of node metrics once, not on
// every round: a cluster without a metrics server is a normal state.
func (a *Agent) logUsage(err error) {
	failed := err != nil
	if a.usageFailed.Swap(failed) == failed {
		return
	}
	if failed {
		a.logger.Warn(a.tr.T("agent.node_metrics_unavailable"), slog.Any("error", err))
		return
	}
	a.logger.Info(a.tr.T("agent.node_metrics_available"))
}

// logRollouts reports a change in the readability of the rollouts once, not
// on every round: an older chart without the apps rule keeps failing.
func (a *Agent) logRollouts(err error) {
	failed := err != nil
	if a.rolloutsFailed == failed {
		return
	}
	a.rolloutsFailed = failed
	if failed {
		a.logger.Warn(a.tr.T("agent.rollouts_unavailable"), slog.Any("error", err))
		return
	}
	a.logger.Info(a.tr.T("agent.rollouts_available"))
}

// watchNodes starts the node watch that feeds the tracker until ctx is
// cancelled. Needs get/list/watch on nodes, which the agent already has;
// without them the tracker reports nothing.
func (a *Agent) watchNodes(ctx context.Context) {
	if a.nodes == nil {
		a.nodes = pulse.NewNodeTracker(a.now)
	}
	if err := a.nodes.Watch(ctx, a.clientset()); err != nil {
		a.logger.Warn(a.tr.T("agent.nodes_watch_failed"), slog.Any("error", err))
	}
}

// nodeGrace returns the periods in which new and cordoned nodes do not turn
// the traffic light red: the cluster settings, the defaults until they exist.
func (a *Agent) nodeGrace() pulse.NodeGrace {
	st := a.settings.Load()
	if st == nil {
		return pulse.DefaultNodeGrace
	}
	return st.Grace()
}

// collect performs one collection round and stores the result.
func (a *Agent) collect(ctx context.Context) {
	if a.rollouts == nil {
		a.rollouts = pulse.NewRolloutClock()
	}
	if a.nodes == nil {
		a.nodes = pulse.NewNodeTracker(a.now)
	}
	cctx, cancel := a.apiContext(ctx)
	opts := pulse.Options{HideImages: a.cfg.HideImages, Now: a.now, Rollouts: a.rollouts,
		Nodes: a.nodes, NodeGrace: a.nodeGrace}
	if a.cfg.NodeMetrics {
		opts.NodeUsage = pulse.MetricsAPIUsage(a.clientset())
	}
	p, err := pulse.CollectWith(cctx, a.clientset(), opts)
	cancel()
	if err != nil {
		a.logger.Warn(a.tr.T("agent.pulse_failed"), slog.Any("error", err))
		return
	}
	a.logUsage(p.UsageError)
	a.logRollouts(p.RolloutError)
	v := a.apiServerVersion(ctx)
	p.ClusterInfo = a.releases.Info(v)
	p.CVE = pulse.CVECheck{State: pulse.CVENoPush}
	if a.cve != nil {
		if v != "" {
			p.CVE = a.cve.Check(cve.Versions{APIServer: v, Kubelets: p.KubeletVersions})
		} else {
			// Without the API-server version its findings would drop out and
			// count as fixed: no statement this round.
			p.CVE = pulse.CVECheck{State: pulse.CVEPending}
		}
	}
	if a.certs != nil {
		a.certs.NoteNodes(p.NodeNames)
		p.Certs = a.certs.Latest()
	}
	a.store.Set(p)
	if a.reporter != nil {
		a.reporter.Observe(p)
	}
	a.updatePeers(ctx)
	a.logger.Info(a.tr.T("agent.pulse_collected"),
		slog.Int("pods_total", p.PodsTotal),
		slog.Int("pods_running", p.PodsRunning),
		slog.Int("pods_pending", p.PodsPending),
		slog.Int("pods_failed", p.PodsFailed),
		slog.Int("pods_succeeded", p.PodsSucceeded),
		slog.Int("pods_unknown", p.PodsUnknown),
		slog.Int("nodes_total", p.NodesTotal),
		slog.Int("nodes_ready", p.NodesReady),
	)
}

// updatePeers tells the store since when the ready sibling replicas have been
// running, so the history can report how far back the replicas together
// reach. Without namespace or selector it does nothing; on error the store
// falls back to this replica's own start. Only the switch from ok to failing
// is logged.
func (a *Agent) updatePeers(ctx context.Context) {
	if a.cfg.PodNamespace == "" || a.cfg.PeerSelector == "" {
		return
	}
	ctx, cancel := a.apiContext(ctx)
	defer cancel()
	list, err := a.clientset().CoreV1().Pods(a.cfg.PodNamespace).List(ctx, metav1.ListOptions{LabelSelector: a.cfg.PeerSelector})
	if err != nil {
		a.store.SetPeersSince(time.Time{})
		if !a.peersFailing {
			a.logger.Warn(a.tr.T("agent.peers_failed"), slog.Any("error", err))
		}
		a.peersFailing = true
		return
	}
	a.peersFailing = false
	a.store.SetPeersSince(pulse.PeersSince(list.Items))
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "info":
		lvl = slog.LevelInfo
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}
