// Package server exposes the collected cluster pulse via the public
// Protobuf/gRPC contract (kubepulse.v1.PulseService).
package server

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/url"
	"slices"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/version"
)

// Server implements kubepulse.v1.PulseServiceServer. It serves the latest
// pulse from the store (written by the agent's pulse loop).
type Server struct {
	kubepulsev1.UnimplementedPulseServiceServer
	store    *pulse.Store
	interval time.Duration
	push     *PushInfo
	renew    *Renewal        // nil: RenewDevice answers Unimplemented (invitations off)
	settings ClusterSettings // nil: cluster settings answer Unimplemented
}

// PushInfo is the push setup of the agent. The report key stays in Keys for
// the reporter; GetPushConfig hands out only the subscribe and detail keys.
type PushInfo struct {
	RelayURL  string
	ClusterID string
	Keys      pushproto.Keys
}

// New returns a PulseService server backed by store. RPCs fail with
// Unavailable until the first pulse has been collected. push == nil means
// push is switched off: GetPushConfig fails with FailedPrecondition.
func New(store *pulse.Store, interval time.Duration, push *PushInfo) *Server {
	return &Server{store: store, interval: interval, push: push}
}

// GetPushConfig returns what an app needs to register at the relay: relay
// URL, cluster ID, subscribe key and detail key. Never the report key.
func (s *Server) GetPushConfig(_ context.Context, _ *kubepulsev1.GetPushConfigRequest) (*kubepulsev1.PushConfig, error) {
	if s.push == nil {
		return nil, status.Error(codes.FailedPrecondition, "push notifications are not enabled")
	}
	return &kubepulsev1.PushConfig{
		RelayUrl:     s.push.RelayURL,
		ClusterId:    s.push.ClusterID,
		SubscribeKey: s.push.Keys.Subscribe[:],
		DetailKey:    s.push.Keys.Detail[:],
	}, nil
}

// GetPulse returns the latest collected pulse.
func (s *Server) GetPulse(_ context.Context, _ *kubepulsev1.GetPulseRequest) (*kubepulsev1.Pulse, error) {
	p, ok := s.store.Get()
	if !ok {
		return nil, status.Error(codes.Unavailable, "no pulse collected yet")
	}
	return toProto(p, s.interval), nil
}

// ListEvents returns the traffic-light changes this replica has recorded,
// newest first, optionally only those at or after req.Since.
func (s *Server) ListEvents(_ context.Context, req *kubepulsev1.ListEventsRequest) (*kubepulsev1.ListEventsResponse, error) {
	var since time.Time
	if ts := req.GetSince(); ts != nil {
		if err := ts.CheckValid(); err != nil {
			return nil, status.Error(codes.InvalidArgument, "invalid since timestamp")
		}
		since = ts.AsTime()
	}
	h := s.store.History(since)
	events := h.Events
	if h.RecordingSince.IsZero() {
		return nil, status.Error(codes.Unavailable, "no pulse collected yet")
	}
	if !req.GetIncludeNodeEvents() { // apps from before node entries
		kept := make([]pulse.Event, 0, len(events))
		for _, e := range events {
			if e.Node == nil {
				kept = append(kept, e)
			}
		}
		events = kept
	}
	if len(events) > pulse.MaxEvents {
		events = events[:pulse.MaxEvents]
	}
	out := &kubepulsev1.ListEventsResponse{RecordingSince: timestamppb.New(h.RecordingSince), CoveredSince: timestamppb.New(h.CoveredSince)}
	if !h.TruncatedBefore.IsZero() {
		out.TruncatedBefore = timestamppb.New(h.TruncatedBefore)
	}
	for _, e := range events {
		out.Events = append(out.Events, &kubepulsev1.PulseEvent{
			Id:            e.ID,
			Time:          timestamppb.New(e.Time),
			From:          kubepulsev1.Status(e.From),
			To:            kubepulsev1.Status(e.To),
			NotReadyNodes: notReadyNodesToProto(e.NotReadyNodes),
			CrashingPods:  crashingPodsToProto(e.CrashingPods, false),
			PodsCrashing:  int32(e.PodsCrashing),
			StuckPods:     stuckPodsToProto(e.StuckPods),
			PodsStuck:     int32(e.PodsStuck),
			NodeEvent:     nodeEventToProto(e.Node),
		})
	}
	return out, nil
}

// WatchPulse sends the latest pulse right away (if one exists) and then
// every interval until the client disconnects.
func (s *Server) WatchPulse(_ *kubepulsev1.WatchPulseRequest, stream kubepulsev1.PulseService_WatchPulseServer) error {
	ctx := stream.Context()
	send := func() error {
		p, ok := s.store.Get()
		if !ok {
			return nil // wait for the first pulse
		}
		return stream.Send(toProto(p, s.interval))
	}
	if err := send(); err != nil {
		return err
	}

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := send(); err != nil {
				return err
			}
		}
	}
}

// Security configures transport security and authentication of the API.
// There is deliberately no plaintext or "auth off" mode.
type Security struct {
	TLS           *tls.Config         // must require client certificates
	Auth          *auth.Authenticator // certificate + OIDC token + RBAC
	Logger        *slog.Logger        // audit log
	RecheckEvery  time.Duration       // re-check of open streams (default 5 min)
	MaxStream     time.Duration       // max stream lifetime (default 1 h)
	MaxConnsPerIP int                 // concurrent connections per source IP (default 64)
	MinAppLevel   int                 // lowest app protocol level served (default version.MinAppLevel)
	// Streams tracks open streams of invited devices for EndDevice; nil =
	// not tracked (they still end at the next recheck).
	Streams *DeviceStreams
}

// Limits of the gRPC server (see design doc).
const (
	maxRecvMsgSize = 4 << 10
	// maxSendMsgSize caps responses explicitly instead of relying on the
	// gRPC server default (math.MaxInt32). The largest legitimate
	// response, ListEvents, is about 5 MB in the worst case (200 events
	// x (20 nodes + 20 crashing + 20 stuck pods) with 253-byte names and no
	// container or image); TestFullHistoryStaysBelowSendLimit keeps it below
	// three quarters of 8 MiB.
	maxSendMsgSize       = 8 << 20
	enrollMaxSendMsgSize = 64 << 10 // certificate chain: a few KiB
	maxHeaderListSize    = 16 << 10 // tokens are a few KiB; 16 KiB is ample
	maxConcurrentStreams = 16
	maxConnections       = 1024 // concurrent TCP connections in total
	defaultMaxConnsPerIP = 64   // per source IP, so one source cannot take all slots
	connectionTimeout    = 5 * time.Second
)

// Serve serves the gRPC API on lis and blocks until ctx is cancelled.
// The caller binds lis, so a taken port is reported before serving starts.
func Serve(ctx context.Context, lis net.Listener, srv *Server, sec Security) error {
	if sec.TLS == nil || sec.Auth == nil || sec.Logger == nil {
		_ = lis.Close()
		return errors.New("gRPC server: TLS, authentication and logger are required")
	}
	if sec.RecheckEvery <= 0 {
		sec.RecheckEvery = 5 * time.Minute
	}
	if sec.MaxStream <= 0 {
		sec.MaxStream = time.Hour
	}
	if sec.MaxConnsPerIP <= 0 {
		sec.MaxConnsPerIP = defaultMaxConnsPerIP
	}
	grpcServer := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(sec.TLS)),
		grpc.UnaryInterceptor(sec.unaryInterceptor),
		grpc.StreamInterceptor(sec.streamInterceptor),
		grpc.MaxRecvMsgSize(maxRecvMsgSize),
		grpc.MaxSendMsgSize(maxSendMsgSize),
		grpc.MaxHeaderListSize(maxHeaderListSize),
		grpc.MaxConcurrentStreams(maxConcurrentStreams),
		grpc.ConnectionTimeout(connectionTimeout),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 30 * time.Second, PermitWithoutStream: false}),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			MaxConnectionIdle:     5 * time.Minute,
			MaxConnectionAge:      time.Hour,
			MaxConnectionAgeGrace: 5 * time.Minute,
		}),
	)
	kubepulsev1.RegisterPulseServiceServer(grpcServer, srv)
	sec.Auth.OnPromotion(sec.auditPromotion)

	go func() {
		<-ctx.Done()
		grpcServer.GracefulStop()
	}()
	lis = newLimitListener(lis, maxConnections, sec.MaxConnsPerIP)
	// A stop we triggered ourselves (ctx cancelled, possibly before Serve got
	// going, which yields grpc.ErrServerStopped) is a clean shutdown.
	if err := grpcServer.Serve(lis); err != nil && ctx.Err() == nil && !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}

// optTime maps a zero time to an unset Timestamp.
func optTime(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func toProto(p pulse.Pulse, interval time.Duration) *kubepulsev1.Pulse {
	out := &kubepulsev1.Pulse{
		Timestamp:        timestamppb.New(p.Timestamp),
		PodsTotal:        int32(p.PodsTotal),
		PodsRunning:      int32(p.PodsRunning),
		PodsPending:      int32(p.PodsPending),
		PodsFailed:       int32(p.PodsFailed),
		PodsSucceeded:    int32(p.PodsSucceeded),
		PodsUnknown:      int32(p.PodsUnknown),
		NodesTotal:       int32(p.NodesTotal),
		NodesReady:       int32(p.NodesReady),
		NodesJoining:     int32(p.NodesJoining),
		NodesMaintenance: int32(p.NodesMaintenance),
		Status:           kubepulsev1.Status(p.Status),
		PodsCrashing:     int32(p.PodsCrashing),
		IntervalSeconds:  int32(interval / time.Second),
		AgentVersion:     version.Version,
		ProtocolLevel:    version.ProtocolLevel,
		MinAppLevel:      version.MinAppLevel,
		PodsStuck:        int32(p.PodsStuck),
		NodesNoticed:     int32(p.NodesNoticed),
	}
	out.Resources = resourcesToProto(p.Resources)
	for _, n := range p.NodeResources {
		out.NodeResources = append(out.NodeResources, &kubepulsev1.NodeResources{Name: n.Name, Resources: resourcesToProto(n.Resources)})
	}
	out.StuckPods = stuckPodsToProto(p.StuckPods)
	out.StuckRollouts, out.RolloutsStuck = rolloutsToProto(p.StuckRollouts, p.RolloutsStuck)
	for _, n := range p.NodeNotices {
		out.NodeNotices = append(out.NodeNotices, &kubepulsev1.NodeNotice{
			Name: n.Name, MemoryPressure: n.MemoryPressure, DiskPressure: n.DiskPressure,
			PidPressure: n.PIDPressure, Unschedulable: n.Unschedulable})
	}
	out.NotReadyNodes = notReadyNodesToProto(p.NotReadyNodes)
	out.CrashingPods = crashingPodsToProto(p.CrashingPods, true)
	out.Cve = cveToProto(p.CVE)
	out.Certs = certsToProto(p.Certs)
	out.ClusterInfo = clusterInfoToProto(p)
	if u := p.PlatformUpdate; u != nil {
		out.PlatformUpdate = &kubepulsev1.PlatformUpdate{Since: optTime(u.Since), NodesDone: clampInt32(u.Done), NodesTotal: clampInt32(u.Total)}
	}
	return out
}

// cveToProto maps the CVE check. A zero check stays unset. Withdrawn
// findings stay with the agent. The list comes from the relay, so its text
// gets the same limits and sanitising as cluster-supplied strings.
func cveToProto(c pulse.CVECheck) *kubepulsev1.CveCheck {
	if c.State == 0 {
		return nil
	}
	out := &kubepulsev1.CveCheck{State: kubepulsev1.CveState(c.State), ListTime: optTime(c.ListTime)}
	for _, f := range c.Findings {
		if f.Withdrawn {
			continue
		}
		out.VulnerabilitiesTotal++
		if len(out.Vulnerabilities) >= maxCVEFindings {
			continue
		}
		v := &kubepulsev1.Vulnerability{
			Id:        pulse.Truncate(f.ID, cveTextLen),
			Component: pulse.Truncate(f.Component, cveTextLen),
			Severity:  cveSeverity(f.Severity),
			Url:       cveURL(f.URL),
			Managed:   f.Managed,
		}
		for i, cur := range f.Current {
			if i >= maxCVECurrent {
				break
			}
			v.Current = append(v.Current, &kubepulsev1.VersionCount{
				Version: pulse.Truncate(cur.Version, cveTextLen), Nodes: int32(cur.Nodes)})
		}
		for i, fx := range f.Fixed {
			if i >= maxCVEFixed {
				break
			}
			v.FixedVersions = append(v.FixedVersions, pulse.Truncate(fx, cveTextLen))
		}
		out.Vulnerabilities = append(out.Vulnerabilities, v)
	}
	return out
}

// clusterInfoToProto maps the versions. It stays unset while none is known.
func clusterInfoToProto(p pulse.Pulse) *kubepulsev1.ClusterInfo {
	c := p.ClusterInfo
	if c.APIServer == "" && len(p.KubeletVersions) == 0 && len(p.Systems) == 0 {
		return nil
	}
	return &kubepulsev1.ClusterInfo{
		ApiServerVersion: pulse.Truncate(c.APIServer, cveTextLen),
		Kubelets:         versionCounts(p.KubeletVersions, cveTextLen),
		KubeletsTotal:    clampInt32(len(p.KubeletVersions)),
		Systems:          versionCounts(p.Systems, systemTextLen),
		SystemsTotal:     clampInt32(len(p.Systems)),
		NewerPatch:       pulse.Truncate(c.NewerPatch, cveTextLen),
		SupportEnds:      optTime(c.SupportEnds),
		Managed:          c.Managed,
		ListTime:         optTime(c.ListTime),
	}
}

// versionCounts lists the versions with their number of nodes: most nodes
// first, then by name, at most maxVersionCounts.
func versionCounts(m map[string]int, textLen int) []*kubepulsev1.VersionCount {
	keys := slices.SortedFunc(maps.Keys(m), func(a, b string) int {
		return cmp.Or(cmp.Compare(m[b], m[a]), cmp.Compare(a, b))
	})
	var out []*kubepulsev1.VersionCount
	for _, k := range keys[:min(len(keys), maxVersionCounts)] {
		out = append(out, &kubepulsev1.VersionCount{Version: pulse.Truncate(k, textLen), Nodes: clampInt32(m[k])})
	}
	return out
}

const (
	// systemTextLen caps the OS image names sent to the app.
	systemTextLen = 96
	// maxVersionCounts caps the versions listed per kind.
	maxVersionCounts = 10
)

// cveTextLen caps the CVE texts sent to the app.
const cveTextLen = 64

// Caps keep a large list from pushing the pulse past the message limit.
const (
	maxCVEFindings = 50
	maxCVECurrent  = 20
	maxCVEFixed    = 10
)

func cveSeverity(s cve.Severity) kubepulsev1.CveSeverity {
	switch s {
	case cve.Low:
		return kubepulsev1.CveSeverity_CVE_SEVERITY_LOW
	case cve.Medium:
		return kubepulsev1.CveSeverity_CVE_SEVERITY_MEDIUM
	case cve.High:
		return kubepulsev1.CveSeverity_CVE_SEVERITY_HIGH
	case cve.Critical:
		return kubepulsev1.CveSeverity_CVE_SEVERITY_CRITICAL
	}
	return kubepulsev1.CveSeverity_CVE_SEVERITY_UNSPECIFIED
}

// cveURL passes only plain https links (no credentials, max 256 bytes) on to the app.
func cveURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(raw) > 256 {
		return ""
	}
	return raw
}

func notReadyNodesToProto(nodes []pulse.NotReadyNode) []*kubepulsev1.NotReadyNode {
	var out []*kubepulsev1.NotReadyNode
	for _, n := range nodes {
		out = append(out, &kubepulsev1.NotReadyNode{Name: n.Name, Since: optTime(n.Since), Reason: n.Reason, State: kubepulsev1.NodeState(n.State)})
	}
	return out
}

// nodeEventToProto maps an event-log entry about the node list; nil stays
// nil. Texts are sanitised again, like all cluster-supplied strings.
func nodeEventToProto(c *pulse.NodeChange) *kubepulsev1.NodeEvent {
	if c == nil {
		return nil
	}
	return &kubepulsev1.NodeEvent{
		Kind:   pulse.Truncate(c.Kind, 32),
		Name:   pulse.Truncate(c.Name, 253),
		Reason: pulse.Truncate(string(c.Reason), 32),
	}
}

// crashingPodsToProto maps crashing pods. withRollout is false for the
// history: rollouts are not part of the event log.
func crashingPodsToProto(pods []pulse.CrashingPod, withRollout bool) []*kubepulsev1.CrashingPod {
	var out []*kubepulsev1.CrashingPod
	for _, c := range pods {
		pod := &kubepulsev1.CrashingPod{
			Namespace: c.Namespace, Name: c.Name, Restarts: int32(c.Restarts), Since: optTime(c.Since),
			Reason: c.Reason, Container: c.Container, Image: c.Image}
		if withRollout {
			pod.Rollout = pulse.Truncate(c.Rollout, rolloutNameLen)
		}
		if c.HasExitCode {
			code := int32(c.ExitCode)
			pod.ExitCode = &code
		}
		out = append(out, pod)
	}
	return out
}

// Limits for the rollout texts sent to the app (Kubernetes names, reasons).
const (
	rolloutNameLen = 253
	rolloutTextLen = 64
)

// rolloutsToProto maps the stuck rollouts. The pulse package already
// sanitises them; the server does it again, caps the list at MaxListed and
// clamps the counters, so the wire never carries negative or oversized values.
// The returned count is the full number, never below the list length.
func rolloutsToProto(rs []pulse.StuckRollout, total int) ([]*kubepulsev1.StuckRollout, int32) {
	count := clampInt32(max(total, len(rs)))
	if len(rs) > pulse.MaxListed {
		rs = rs[:pulse.MaxListed]
	}
	var out []*kubepulsev1.StuckRollout
	for _, r := range rs {
		out = append(out, &kubepulsev1.StuckRollout{
			Namespace: pulse.Truncate(r.Namespace, rolloutNameLen),
			Name:      pulse.Truncate(r.Name, rolloutNameLen),
			Kind:      pulse.Truncate(r.Kind, rolloutTextLen),
			Reason:    pulse.Truncate(r.Reason, rolloutTextLen),
			Ready:     clampInt32(r.Ready),
			Updated:   clampInt32(r.Updated),
			Desired:   clampInt32(r.Desired),
			Restarts:  clampInt32(r.Restarts),
			Since:     optTime(r.Since),
		})
	}
	return out, count
}

// Limits for the certificate texts sent to the app.
const (
	certNameLen        = 253
	certTextLen        = 64
	certMaxSources     = 10
	certFingerprintLen = 64
)

// certsToProto maps the core certificates. The agent keeps node names,
// withdrawn fingerprints and its completeness flag to itself. Unset until a
// check has run. Texts are sanitised again, sources and list capped, counters
// clamped, and a fingerprint that is not 64 hex characters is dropped.
func certsToProto(c pulse.CertCheck) *kubepulsev1.CertCheck {
	if c.CheckedTime.IsZero() {
		return nil
	}
	list := c.Certs
	if len(list) > pulse.MaxCerts {
		list = list[:pulse.MaxCerts]
	}
	out := &kubepulsev1.CertCheck{
		CheckedTime:         timestamppb.New(c.CheckedTime),
		KubeletState:        kubeletStateToProto(c.KubeletState),
		KubeletsUnreachable: clampInt32(c.KubeletsUnreachable),
		CertificatesTotal:   clampInt32(max(c.Total, len(list))),
	}
	for _, ce := range list {
		srcs := ce.Sources
		if len(srcs) > certMaxSources {
			srcs = srcs[:certMaxSources]
		}
		pc := &kubepulsev1.Certificate{
			Subject:     pulse.Truncate(ce.Subject, certTextLen),
			NotAfter:    optTime(ce.NotAfter),
			Fingerprint: hexFingerprint(ce.Fingerprint),
			LastRead:    optTime(ce.LastRead),
		}
		for _, s := range srcs {
			pc.Sources = append(pc.Sources, &kubepulsev1.CertSource{
				Kind: pulse.Truncate(s.Kind, certTextLen),
				Name: pulse.Truncate(s.Name, certNameLen),
			})
		}
		out.Certificates = append(out.Certificates, pc)
	}
	return out
}

// hexFingerprint returns fp when it is a SHA-256 in lower-case hex, else "".
func hexFingerprint(fp string) string {
	if len(fp) != certFingerprintLen {
		return ""
	}
	for _, r := range fp {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return ""
		}
	}
	return fp
}

// kubeletStateToProto maps the agent's state; unknown values become
// unspecified.
func kubeletStateToProto(s pulse.KubeletState) kubepulsev1.KubeletCertState {
	switch s {
	case pulse.KubeletStateOff, pulse.KubeletStateNoAccess, pulse.KubeletStatePartial, pulse.KubeletStateOK:
		return kubepulsev1.KubeletCertState(s)
	}
	return kubepulsev1.KubeletCertState_KUBELET_CERT_STATE_UNSPECIFIED
}

// clampInt32 keeps n within 0..MaxInt32.
func clampInt32(n int) int32 {
	return int32(min(max(n, 0), math.MaxInt32))
}

func resourcesToProto(r pulse.Resources) *kubepulsev1.Resources {
	out := &kubepulsev1.Resources{
		CpuCapacityMilli: r.CPUCapacityMilli, CpuRequestedMilli: r.CPURequestedMilli,
		MemoryCapacityBytes: r.MemoryCapacity, MemoryRequestedBytes: r.MemoryRequested,
		Pods: int32(r.Pods), PodsCapacity: int32(r.PodsCapacity),
	}
	if r.HasUsage {
		cpu, mem := r.CPUUsedMilli, r.MemoryUsed
		out.CpuUsedMilli, out.MemoryUsedBytes = &cpu, &mem
	}
	return out
}

func stuckPodsToProto(pods []pulse.StuckPod) []*kubepulsev1.StuckPod {
	var out []*kubepulsev1.StuckPod
	for _, s := range pods {
		out = append(out, &kubepulsev1.StuckPod{
			Namespace: s.Namespace, Name: s.Name, Reason: s.Reason,
			Container: s.Container, Image: s.Image, Since: optTime(s.Since)})
	}
	return out
}
