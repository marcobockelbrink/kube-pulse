package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/version"
)

func startTestServer(t *testing.T, store *pulse.Store) kubepulsev1.PulseServiceClient {
	t.Helper()
	return startTestServerPush(t, store, nil)
}

func startTestServerPush(t *testing.T, store *pulse.Store, push *PushInfo) kubepulsev1.PulseServiceClient {
	t.Helper()
	lis := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	kubepulsev1.RegisterPulseServiceServer(grpcServer, New(store, 50*time.Millisecond, push))
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.Stop)

	conn, err := grpc.NewClient("passthrough://bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return kubepulsev1.NewPulseServiceClient(conn)
}

func TestGetPulse(t *testing.T) {
	store := &pulse.Store{}
	store.Set(pulse.Pulse{Timestamp: time.Now(), PodsTotal: 1, PodsRunning: 1, NodesTotal: 1, NodesReady: 1})
	client := startTestServer(t, store)

	p, err := client.GetPulse(context.Background(), &kubepulsev1.GetPulseRequest{})
	if err != nil {
		t.Fatalf("GetPulse: %v", err)
	}
	if p.PodsTotal != 1 || p.PodsRunning != 1 || p.NodesTotal != 1 || p.NodesReady != 1 {
		t.Errorf("unexpected pulse: %+v", p)
	}
	if p.Timestamp == nil {
		t.Error("timestamp missing")
	}
}

// Verhalten: Der Puls nennt die Build-Version des Agenten, damit die App sie
// je Cluster anzeigen kann.
func TestGetPulseCarriesAgentVersion(t *testing.T) {
	old := version.Version
	version.Version = "1.2.3"
	t.Cleanup(func() { version.Version = old })
	store := &pulse.Store{}
	store.Set(pulse.Pulse{Timestamp: time.Now()})
	client := startTestServer(t, store)

	p, err := client.GetPulse(context.Background(), &kubepulsev1.GetPulseRequest{})
	if err != nil {
		t.Fatalf("GetPulse: %v", err)
	}
	if p.GetAgentVersion() != "1.2.3" {
		t.Errorf("agent_version = %q, want 1.2.3", p.GetAgentVersion())
	}
}

// Verhalten: Der Puls nennt den Protokollstand des Agenten und den Mindeststand
// der App, damit die App erkennt, ob sie zu alt ist.
func TestPulseCarriesProtocolLevels(t *testing.T) {
	store := &pulse.Store{}
	store.Set(pulse.Pulse{Timestamp: time.Now()})
	client := startTestServer(t, store)

	p, err := client.GetPulse(context.Background(), &kubepulsev1.GetPulseRequest{})
	if err != nil {
		t.Fatalf("GetPulse: %v", err)
	}
	if p.GetProtocolLevel() != 1 {
		t.Errorf("protocol_level = %d, want 1", p.GetProtocolLevel())
	}
	if p.GetMinAppLevel() != 1 {
		t.Errorf("min_app_level = %d, want 1", p.GetMinAppLevel())
	}
}

func TestGetPulseUnavailableWhenEmpty(t *testing.T) {
	client := startTestServer(t, &pulse.Store{})
	_, err := client.GetPulse(context.Background(), &kubepulsev1.GetPulseRequest{})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable, got %v", err)
	}
}

func TestWatchPulseStreams(t *testing.T) {
	store := &pulse.Store{}
	store.Set(pulse.Pulse{Timestamp: time.Now(), PodsTotal: 1, PodsPending: 1})
	client := startTestServer(t, store)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	stream, err := client.WatchPulse(ctx, &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatalf("WatchPulse: %v", err)
	}
	p, err := stream.Recv()
	if err != nil {
		t.Fatalf("Recv: %v", err)
	}
	if p.PodsTotal != 1 || p.PodsPending != 1 {
		t.Errorf("unexpected streamed pulse: %+v", p)
	}
}

// Verhalten: Wer WatchPulse öffnet, bekommt den vorhandenen Puls sofort und
// wartet nicht erst ein ganzes Intervall (Default 30s) auf den ersten Wert.
func TestWatchPulseSendsCurrentPulseImmediately(t *testing.T) {
	store := &pulse.Store{}
	store.Set(pulse.Pulse{Timestamp: time.Now(), PodsTotal: 3})

	lis := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	kubepulsev1.RegisterPulseServiceServer(grpcServer, New(store, time.Minute, nil))
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.Stop)
	conn, err := grpc.NewClient("passthrough://bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stream, err := kubepulsev1.NewPulseServiceClient(conn).WatchPulse(ctx, &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatalf("WatchPulse: %v", err)
	}
	p, err := stream.Recv()
	if err != nil {
		t.Fatalf("no pulse within 1s although one was stored (interval 1m): %v", err)
	}
	if p.PodsTotal != 3 {
		t.Errorf("unexpected pulse: %+v", p)
	}
}

func TestGetPulseCarriesStatus(t *testing.T) {
	store := &pulse.Store{}
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store.Set(pulse.Pulse{
		Timestamp: time.Now(), NodesTotal: 1, NodesReady: 1,
		Status:        pulse.StatusYellow,
		PodsCrashing:  5,
		CrashingPods:  []pulse.CrashingPod{{Namespace: "prod", Name: "api-0", Restarts: 14, Since: since}, {Namespace: "a", Name: "b"}},
		NotReadyNodes: []pulse.NotReadyNode{{Name: "n1", Reason: "KubeletNotReady"}},
	})
	srv := New(store, 30*time.Second, nil)
	got, err := srv.GetPulse(context.Background(), &kubepulsev1.GetPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != kubepulsev1.Status_STATUS_YELLOW || got.PodsCrashing != 5 || got.IntervalSeconds != 30 {
		t.Fatalf("status/crashing/interval wrong: %v", got)
	}
	if len(got.CrashingPods) != 2 || got.CrashingPods[0].Namespace != "prod" || got.CrashingPods[0].Restarts != 14 ||
		!got.CrashingPods[0].Since.AsTime().Equal(since) {
		t.Fatalf("crashing pods wrong: %v", got.CrashingPods)
	}
	if got.CrashingPods[1].Since != nil {
		t.Errorf("zero Since must be nil, got %v", got.CrashingPods[1].Since)
	}
	if len(got.NotReadyNodes) != 1 || got.NotReadyNodes[0].Name != "n1" || got.NotReadyNodes[0].Reason != "KubeletNotReady" || got.NotReadyNodes[0].Since != nil {
		t.Fatalf("not ready nodes wrong: %v", got.NotReadyNodes)
	}
}

func TestProtoFieldNumbersStable(t *testing.T) {
	want := map[string]int{
		"timestamp": 1, "pods_total": 2, "pods_running": 3, "pods_pending": 4, "pods_failed": 5,
		"pods_succeeded": 6, "pods_unknown": 7, "nodes_total": 8, "nodes_ready": 9,
		"status": 10, "not_ready_nodes": 11, "crashing_pods": 12, "pods_crashing": 13, "interval_seconds": 14, "agent_version": 15,
		"protocol_level": 16, "min_app_level": 17,
		"stuck_pods": 18, "pods_stuck": 19, "node_notices": 20, "nodes_noticed": 21,
		"resources": 22, "node_resources": 23, "cve": 24, "certs": 25,
		"stuck_rollouts": 26, "rollouts_stuck": 27, "nodes_joining": 28, "nodes_maintenance": 29,
		"platform_update": 30,
	}
	fields := (&kubepulsev1.Pulse{}).ProtoReflect().Descriptor().Fields()
	for name, num := range want {
		f := fields.ByName(protoreflect.Name(name))
		if f == nil || int(f.Number()) != num {
			t.Errorf("field %s: want number %d, got %v", name, num, f)
		}
	}
	for msg, nums := range map[protoreflect.ProtoMessage]map[string]int{
		&kubepulsev1.PlatformUpdate{}: {"since": 1, "nodes_done": 2, "nodes_total": 3},
		&kubepulsev1.CertSource{}:     {"kind": 1, "name": 2},
		&kubepulsev1.Certificate{}:    {"sources": 1, "subject": 2, "not_after": 3, "fingerprint": 4, "last_read": 5},
		&kubepulsev1.CertCheck{}:      {"checked_time": 1, "certificates": 2, "kubelet_state": 3, "kubelets_unreachable": 4, "certificates_total": 5},
	} {
		fs := msg.ProtoReflect().Descriptor().Fields()
		for name, num := range nums {
			if f := fs.ByName(protoreflect.Name(name)); f == nil || int(f.Number()) != num {
				t.Errorf("%s.%s: want number %d, got %v", msg.ProtoReflect().Descriptor().Name(), name, num, f)
			}
		}
	}
	for name, num := range map[string]int{"NOT_READY": 1, "JOINING": 2, "MAINTENANCE": 3} {
		v := kubepulsev1.NodeState(0).Descriptor().Values().ByName(protoreflect.Name("NODE_STATE_" + name))
		if v == nil || int(v.Number()) != num {
			t.Errorf("enum NodeState %s: want %d, got %v", name, num, v)
		}
	}
	for name, num := range map[string]int{"OFF": 1, "NO_ACCESS": 2, "PARTIAL": 3, "OK": 4} {
		v := kubepulsev1.KubeletCertState(0).Descriptor().Values().ByName(protoreflect.Name("KUBELET_CERT_STATE_" + name))
		if v == nil || int(v.Number()) != num {
			t.Errorf("enum %s: want %d, got %v", name, num, v)
		}
	}
}

// Verhalten: ListEvents liefert den Verlauf der Replika (neueste zuerst) mit
// allen Feldern und der Startzeit der Aufzeichnung.
func TestListEventsMapsFields(t *testing.T) {
	store := &pulse.Store{}
	t0 := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	since := t0.Add(-time.Minute)
	store.Set(pulse.Pulse{Timestamp: t0, Status: pulse.StatusGreen})
	store.Set(pulse.Pulse{Timestamp: t0.Add(time.Minute), Status: pulse.StatusRed, PodsCrashing: 3,
		CrashingPods:  []pulse.CrashingPod{{Namespace: "prod", Name: "api-0", Restarts: 14, Since: since}},
		NotReadyNodes: []pulse.NotReadyNode{{Name: "n1", Reason: "KubeletNotReady"}}})
	client := startTestServer(t, store)

	resp, err := client.ListEvents(context.Background(), &kubepulsev1.ListEventsRequest{})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if !resp.GetRecordingSince().AsTime().Equal(t0) {
		t.Errorf("recording_since = %v, want %v", resp.GetRecordingSince().AsTime(), t0)
	}
	ev := resp.GetEvents()
	if len(ev) != 2 {
		t.Fatalf("want 2 events, got %v", ev)
	}
	red, start := ev[0], ev[1]
	if start.GetFrom() != kubepulsev1.Status_STATUS_UNSPECIFIED || start.GetTo() != kubepulsev1.Status_STATUS_GREEN || !start.GetTime().AsTime().Equal(t0) {
		t.Errorf("start entry wrong: %v", start)
	}
	if red.GetFrom() != kubepulsev1.Status_STATUS_GREEN || red.GetTo() != kubepulsev1.Status_STATUS_RED ||
		!red.GetTime().AsTime().Equal(t0.Add(time.Minute)) || red.GetPodsCrashing() != 3 || len(red.GetId()) != 32 || red.GetId() == start.GetId() {
		t.Errorf("red entry wrong: %v", red)
	}
	if cp := red.GetCrashingPods(); len(cp) != 1 || cp[0].GetNamespace() != "prod" || cp[0].GetName() != "api-0" ||
		cp[0].GetRestarts() != 14 || !cp[0].GetSince().AsTime().Equal(since) {
		t.Errorf("crashing pods wrong: %v", cp)
	}
	if n := red.GetNotReadyNodes(); len(n) != 1 || n[0].GetName() != "n1" || n[0].GetReason() != "KubeletNotReady" || n[0].GetSince() != nil {
		t.Errorf("not ready nodes wrong: %v", n)
	}

	resp, err = client.ListEvents(context.Background(), &kubepulsev1.ListEventsRequest{Since: timestamppb.New(t0.Add(30 * time.Second))})
	if err != nil || len(resp.GetEvents()) != 1 || resp.GetEvents()[0].GetTo() != kubepulsev1.Status_STATUS_RED {
		t.Fatalf("since filter: want only the red entry, got %v err=%v", resp.GetEvents(), err)
	}
}

// Verhalten: ListEvents setzt covered_since (frühestens der eigene Start) und
// truncated_before nur, wenn der Verlauf gekürzt wurde.
func TestListEventsSetsCoverageFields(t *testing.T) {
	store := &pulse.Store{}
	t0 := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	store.Set(pulse.Pulse{Timestamp: t0, Status: pulse.StatusGreen})
	client := startTestServer(t, store)
	resp, err := client.ListEvents(context.Background(), &kubepulsev1.ListEventsRequest{})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if !resp.GetCoveredSince().AsTime().Equal(t0) {
		t.Errorf("covered_since = %v, want %v", resp.GetCoveredSince().AsTime(), t0)
	}
	if resp.GetTruncatedBefore() != nil {
		t.Errorf("truncated_before must be nil when nothing was dropped, got %v", resp.GetTruncatedBefore())
	}

	peer := t0.Add(-2 * time.Hour)
	store.SetPeersSince(peer)
	for i := 1; i <= pulse.MaxEvents; i++ {
		st := pulse.StatusYellow
		if i%2 == 0 {
			st = pulse.StatusGreen
		}
		store.Set(pulse.Pulse{Timestamp: t0.Add(time.Duration(i) * time.Second), Status: st})
	}
	resp, err = client.ListEvents(context.Background(), &kubepulsev1.ListEventsRequest{})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if !resp.GetCoveredSince().AsTime().Equal(peer) {
		t.Errorf("covered_since = %v, want peer start %v", resp.GetCoveredSince().AsTime(), peer)
	}
	if want := t0; resp.GetTruncatedBefore() == nil || !resp.GetTruncatedBefore().AsTime().Equal(want) {
		t.Errorf("truncated_before = %v, want %v", resp.GetTruncatedBefore(), want)
	}
}

// Verhalten: Vor dem ersten Puls antwortet ListEvents wie GetPulse mit
// Unavailable; ein ungültiger Zeitstempel ist InvalidArgument.
func TestListEventsErrors(t *testing.T) {
	client := startTestServer(t, &pulse.Store{})
	if _, err := client.ListEvents(context.Background(), &kubepulsev1.ListEventsRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable before first pulse, got %v", err)
	}
	store := &pulse.Store{}
	store.Set(pulse.Pulse{Timestamp: time.Now(), Status: pulse.StatusGreen})
	client = startTestServer(t, store)
	_, err := client.ListEvents(context.Background(), &kubepulsev1.ListEventsRequest{Since: &timestamppb.Timestamp{Seconds: 1, Nanos: -1}})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for invalid since, got %v", err)
	}
}

// Verhalten: Die Feldnummern der Verlauf-Nachrichten bleiben stabil.
func TestEventProtoFieldNumbersStable(t *testing.T) {
	for msg, want := range map[protoreflect.ProtoMessage]map[string]int{
		&kubepulsev1.ListEventsRequest{}:  {"since": 1, "include_node_events": 2},
		&kubepulsev1.ListEventsResponse{}: {"events": 1, "recording_since": 2, "covered_since": 3, "truncated_before": 4},
		&kubepulsev1.PulseEvent{}: {"id": 1, "time": 2, "from": 3, "to": 4, "not_ready_nodes": 5,
			"crashing_pods": 6, "pods_crashing": 7, "stuck_pods": 8, "pods_stuck": 9, "node_event": 10},
		&kubepulsev1.NotReadyNode{}: {"name": 1, "since": 2, "reason": 3, "state": 4},
		&kubepulsev1.NodeEvent{}:    {"kind": 1, "name": 2, "reason": 3},
		&kubepulsev1.CrashingPod{}: {"namespace": 1, "name": 2, "restarts": 3, "since": 4,
			"reason": 5, "exit_code": 6, "container": 7, "image": 8, "rollout": 9},
		&kubepulsev1.StuckRollout{}: {"namespace": 1, "name": 2, "kind": 3, "reason": 4, "ready": 5,
			"updated": 6, "desired": 7, "restarts": 8, "since": 9},
		&kubepulsev1.Resources{}: {"cpu_capacity_milli": 1, "cpu_requested_milli": 2, "cpu_used_milli": 3,
			"memory_capacity_bytes": 4, "memory_requested_bytes": 5, "memory_used_bytes": 6, "pods": 7, "pods_capacity": 8},
		&kubepulsev1.NodeResources{}: {"name": 1, "resources": 2},
		&kubepulsev1.StuckPod{}:      {"namespace": 1, "name": 2, "reason": 3, "container": 4, "image": 5, "since": 6},
		&kubepulsev1.NodeNotice{}:    {"name": 1, "memory_pressure": 2, "disk_pressure": 3, "pid_pressure": 4, "unschedulable": 5},
	} {
		fields := msg.ProtoReflect().Descriptor().Fields()
		if fields.Len() != len(want) {
			t.Errorf("%s: want %d fields, got %d", msg.ProtoReflect().Descriptor().Name(), len(want), fields.Len())
		}
		for name, num := range want {
			if f := fields.ByName(protoreflect.Name(name)); f == nil || int(f.Number()) != num {
				t.Errorf("%s.%s: want number %d, got %v", msg.ProtoReflect().Descriptor().Name(), name, num, f)
			}
		}
	}
}

// testPushInfo builds a PushInfo from a fixed push key, the way the agent will.
func testPushInfo(t *testing.T) *PushInfo {
	t.Helper()
	pk, err := pushproto.ParsePushKey("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	if err != nil {
		t.Fatal(err)
	}
	keys := pushproto.Derive(pk)
	return &PushInfo{
		RelayURL:  "https://relay.example.test",
		ClusterID: pushproto.ClusterID(keys.Report, keys.Subscribe),
		Keys:      keys,
	}
}

// Verhalten: Ohne Push (nil) meldet GetPushConfig "Voraussetzung nicht
// erfüllt", damit die App den Schalter ausblendet.
func TestGetPushConfigDisabled(t *testing.T) {
	client := startTestServerPush(t, &pulse.Store{}, nil)
	_, err := client.GetPushConfig(context.Background(), &kubepulsev1.GetPushConfigRequest{})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("want FailedPrecondition, got %v", err)
	}
}

// Verhalten: Die Antwort nennt Relay, Cluster-ID sowie Subscribe- und
// Detail-Schlüssel, aber nirgends den Report-Schlüssel oder den push_key.
func TestGetPushConfigNeverLeaksReportKey(t *testing.T) {
	push := testPushInfo(t)
	client := startTestServerPush(t, &pulse.Store{}, push)
	resp, err := client.GetPushConfig(context.Background(), &kubepulsev1.GetPushConfigRequest{})
	if err != nil {
		t.Fatalf("GetPushConfig: %v", err)
	}
	if resp.GetRelayUrl() != push.RelayURL || resp.GetClusterId() != push.ClusterID ||
		!bytes.Equal(resp.GetSubscribeKey(), push.Keys.Subscribe[:]) || !bytes.Equal(resp.GetDetailKey(), push.Keys.Detail[:]) {
		t.Errorf("unexpected response: %+v", resp)
	}
	pk, _ := pushproto.ParsePushKey("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	wire, err := proto.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	for name, secret := range map[string][]byte{"report_key": push.Keys.Report[:], "push_key": pk[:]} {
		if bytes.Contains(wire, secret) {
			t.Errorf("response contains the %s bytes", name)
		}
	}
}

// --- RenewDevice (Task 8) ---

const day = 24 * time.Hour

// newCSR returns a CSR (DER) over a new P-256 key built from tmpl.
func newCSR(t *testing.T, tmpl *x509.CertificateRequest) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, tmpl, key)
	if err != nil {
		t.Fatal(err)
	}
	return csr, key
}

// renew calls RenewDevice with cert and a fresh key; on success it returns
// the new certificate together with its key.
func (e *secureEnv) renew(t *testing.T, cert tls.Certificate) (tls.Certificate, *kubepulsev1.RenewDeviceResponse, error) {
	t.Helper()
	csr, key := newCSR(t, &x509.CertificateRequest{})
	resp, err := e.client(t, &cert).RenewDevice(noToken(t), &kubepulsev1.RenewDeviceRequest{CsrDer: csr})
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leaf, perr := x509.ParseCertificate(resp.GetCertificateChainDer()[0])
	if perr != nil {
		t.Fatalf("renewed certificate does not parse: %v", perr)
	}
	return tls.Certificate{Certificate: resp.GetCertificateChainDer(), PrivateKey: key, Leaf: leaf}, resp, nil
}

// signedInviteCert issues an invite certificate with the real signer (30
// days, NotBefore one minute ago) and records a redeemed entry naming it.
func (e *secureEnv) signedInviteCert(t *testing.T, person, device string) tls.Certificate {
	t.Helper()
	csr, key := newCSR(t, &x509.CertificateRequest{})
	chain, _, err := e.signer.SignInvite(csr, person, device)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(chain[0])
	c := tls.Certificate{Certificate: chain, PrivateKey: key, Leaf: leaf}
	e.entries.set(invite.Invitation{ID: "inv-" + device[:4], ResourceVersion: "1", Person: person, RedeemedAt: time.Now().Add(-time.Hour),
		DeviceID: device, CertSHA256: certSHA256(c), CertNotAfter: leaf.NotAfter})
	return c
}

func wantNoCert(t *testing.T, resp *kubepulsev1.RenewDeviceResponse) {
	t.Helper()
	if resp != nil && len(resp.GetCertificateChainDer()) > 0 {
		t.Fatal("no certificate may be handed out")
	}
}

// Verhalten: Verlängern stellt ein Zertifikat für dieselbe Person und
// dieselbe Geräte-Kennung aus (genau eine URI, clientAuth), trägt es nur als
// ausstehend ein und lässt gültigen Fingerabdruck, Einlösezeit und
// Geräte-Kennung unangetastet.
func TestRenewKeepsDeviceID(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	old := e.inviteCert(t, "anna", testDevice)
	before := e.entries.get(testDevice)
	n, resp, err := e.renew(t, old)
	if err != nil {
		t.Fatalf("RenewDevice: %v", err)
	}
	id, err := auth.IdentityFromCert(n.Leaf)
	if err != nil || id.Kind != auth.KindInvite || id.Person != "anna" || id.DeviceID != testDevice || len(n.Leaf.URIs) != 1 {
		t.Fatalf("renewed identity %+v (%v), URIs %v", id, err, n.Leaf.URIs)
	}
	if !resp.GetNotAfter().AsTime().Equal(n.Leaf.NotAfter) || len(resp.GetCertificateChainDer()) != 2 {
		t.Errorf("response not_after %v vs leaf %v, chain length %d", resp.GetNotAfter().AsTime(), n.Leaf.NotAfter, len(resp.GetCertificateChainDer()))
	}
	got := e.entries.get(testDevice)
	if got.PendingCertSHA256 != certSHA256(n) {
		t.Errorf("pending = %q, want the renewed certificate", got.PendingCertSHA256)
	}
	if got.CertSHA256 != before.CertSHA256 || got.DeviceID != before.DeviceID || !got.RedeemedAt.Equal(before.RedeemedAt) ||
		!got.CertNotAfter.Equal(before.CertNotAfter) || got.Person != before.Person {
		t.Errorf("renewal may write only pendingCertSHA256: %+v -> %+v", before, got)
	}
}

// Verhalten: Aus der CSR zählt nur der öffentliche Schlüssel; Namen, URIs
// und DNS-Namen darin werden nicht übernommen.
func TestRenewIgnoresCSRNames(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	old := e.inviteCert(t, "anna", testDevice)
	evil, _ := url.Parse("kubepulse-invite://invite/bob/" + otherDevice)
	csr, key := newCSR(t, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "admin"}, DNSNames: []string{"evil.example"},
		URIs: []*url.URL{evil}})
	resp, err := e.client(t, &old).RenewDevice(noToken(t), &kubepulsev1.RenewDeviceRequest{CsrDer: csr})
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(resp.GetCertificateChainDer()[0])
	if leaf.Subject.CommonName == "admin" || len(leaf.DNSNames) != 0 || len(leaf.URIs) != 1 ||
		leaf.URIs[0].String() != "kubepulse-invite://invite/anna/"+testDevice {
		t.Fatalf("CSR names leaked into the certificate: CN=%q DNS=%v URIs=%v", leaf.Subject.CommonName, leaf.DNSNames, leaf.URIs)
	}
	if !leaf.PublicKey.(*ecdsa.PublicKey).Equal(&key.PublicKey) {
		t.Error("the certificate must carry the CSR's public key")
	}
}

// Verhalten: Hat das Zertifikat noch 20 Tage oder mehr, wird nicht
// verlängert (FailedPrecondition, kein Schreiben); ab weniger als 20 Tagen
// schon. Es zählt die Uhr des Agenten.
func TestRenewTooEarly(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.signedInviteCert(t, "anna", testDevice) // 30 days
	_, resp, err := e.renew(t, c)
	if code(err) != codes.FailedPrecondition {
		t.Fatalf("30 days left: want FailedPrecondition, got %v", err)
	}
	wantNoCert(t, resp)
	e.clockOffset.Store(int64(9 * day))
	if _, _, err := e.renew(t, c); code(err) != codes.FailedPrecondition {
		t.Fatalf("21 days left: want FailedPrecondition, got %v", err)
	}
	if n := e.entries.writes(); n != 0 {
		t.Fatalf("no write when renewing too early, got %d", n)
	}
	e.clockOffset.Store(int64(11 * day))
	if _, _, err := e.renew(t, c); err != nil {
		t.Fatalf("19 days left: want renewed, got %v", err)
	}
}

// Verhalten: Ein OIDC-Gerät verlängert hier nicht (FailedPrecondition),
// auch mit gültigem Token; nichts wird geschrieben oder ausgestellt.
func TestRenewOIDCDeviceRejected(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.pki.ClientCert(t, "kc", "alice")
	csr, _ := newCSR(t, &x509.CertificateRequest{})
	resp, err := e.client(t, &c).RenewDevice(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.RenewDeviceRequest{CsrDer: csr})
	if code(err) != codes.FailedPrecondition {
		t.Fatalf("OIDC device: want FailedPrecondition, got %v", err)
	}
	wantNoCert(t, resp)
	if n := e.entries.writes(); n != 0 {
		t.Fatalf("no write for an OIDC device, got %d", n)
	}
}

// Verhalten: Ohne RBAC-Bindung für invite:<person> wird nicht verlängert
// (PermissionDenied „access_denied“).
func TestRenewWithoutBindingDenied(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.inviteCert(t, "anna", testDevice)
	e.allowed.Store(false)
	_, resp, err := e.renew(t, c)
	if code(err) != codes.PermissionDenied || status.Convert(err).Message() != "access_denied" {
		t.Fatalf("want PermissionDenied 'access_denied', got %v", err)
	}
	wantNoCert(t, resp)
	if n := e.entries.writes(); n != 0 {
		t.Fatalf("no write without RBAC, got %d", n)
	}
}

// Verhalten: Ein zweites Verlängern (nach der 10-Minuten-Grenze) ersetzt das
// ausstehende Zertifikat; das erste ausstehende gilt danach nie (frisch
// Unavailable, später revoked, siehe auth), das alte weiter.
func TestSecondRenewReplacesPending(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	old := e.inviteCert(t, "anna", testDevice)
	first, _, err := e.renew(t, old)
	if err != nil {
		t.Fatal(err)
	}
	e.clockOffset.Store(int64(renewEvery + time.Minute))
	second, _, err := e.renew(t, old)
	if err != nil {
		t.Fatalf("second renewal: %v", err)
	}
	if got := e.entries.get(testDevice); got.PendingCertSHA256 != certSHA256(second) || got.CertSHA256 != certSHA256(old) {
		t.Fatalf("entry after two renewals: %+v", got)
	}
	_, err = e.client(t, &first).GetPulse(noToken(t), &kubepulsev1.GetPulseRequest{})
	if code(err) != codes.Unavailable { // just issued: could still be invisible to the watch
		t.Fatalf("replaced pending certificate: want refused (Unavailable while fresh), got %v", err)
	}
	if _, err := e.client(t, &old).GetPulse(noToken(t), &kubepulsev1.GetPulseRequest{}); err != nil {
		t.Fatalf("old certificate must keep working: %v", err)
	}
}

// Verhalten: Ein Aufruf mit dem ausstehenden Zertifikat verlängert nicht: er
// übernimmt es (danach ist es das gültige), stellt aber nichts aus
// (FailedPrecondition), auch wenn die 20-Tage-Regel es erlauben würde.
func TestRenewWithPendingCertDoesNotRenew(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	old := e.inviteCert(t, "anna", testDevice)
	n, _, err := e.renew(t, old)
	if err != nil {
		t.Fatal(err)
	}
	e.clockOffset.Store(int64(11 * day)) // n now has 19 days left
	_, resp, err := e.renew(t, n)
	if code(err) != codes.FailedPrecondition {
		t.Fatalf("renewal with the pending certificate: want FailedPrecondition, got %v", err)
	}
	wantNoCert(t, resp)
	if got := e.entries.get(testDevice); got.CertSHA256 != certSHA256(n) || got.PendingCertSHA256 != "" {
		t.Fatalf("the call must have promoted the pending certificate and nothing else: %+v", got)
	}
	if _, _, err := e.renew(t, n); err != nil {
		t.Fatalf("a later call with the now current certificate may renew: %v", err)
	}
}

// Verhalten: Schlägt das Schreiben fehl, gibt es kein Zertifikat
// (Unavailable); der Eintrag bleibt unverändert.
func TestRenewWriteFailureReturnsNoCertificate(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.inviteCert(t, "anna", testDevice)
	before := e.entries.get(testDevice)
	e.entries.setUpdErr(errors.New("etcdserver: request timed out"))
	_, resp, err := e.renew(t, c)
	if code(err) != codes.Unavailable {
		t.Fatalf("want Unavailable, got %v", err)
	}
	wantNoCert(t, resp)
	if got := e.entries.get(testDevice); got != before {
		t.Errorf("entry changed: %+v", got)
	}
}

// Verhalten: Bei einem Versionskonflikt gibt es kein Zertifikat (Aborted,
// die App versucht es später), kein zweiter Schreibversuch.
func TestRenewConflictReturnsNoCertificate(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.inviteCert(t, "anna", testDevice)
	e.entries.setUpdErr(invite.ErrConflict)
	_, resp, err := e.renew(t, c)
	if code(err) != codes.Aborted {
		t.Fatalf("want Aborted, got %v", err)
	}
	wantNoCert(t, resp)
	if n := e.entries.writes(); n != 1 {
		t.Fatalf("exactly one write attempt, no retry; got %d", n)
	}
}

// Verhalten: Ist der Eintrag gelöscht, wird nicht verlängert: die Anmeldung
// scheitert vorher (revoked; ein ganz frisches Zertifikat bekommt
// Unavailable, aber auch kein neues).
func TestRenewAfterEntryDeletedDenied(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.inviteCert(t, "anna", testDevice)
	e.entries.remove(testDevice)
	_, resp, err := e.renew(t, c)
	wantRevoked(t, err)
	wantNoCert(t, resp)

	fresh := e.signedInviteCert(t, "anna", otherDevice)
	e.entries.remove(otherDevice)
	e.clockOffset.Store(int64(11 * day))
	_, resp, err = e.renew(t, fresh)
	if code(err) != codes.Unavailable {
		t.Fatalf("fresh certificate without entry: want Unavailable, got %v", err)
	}
	wantNoCert(t, resp)
	if n := e.entries.writes(); n != 0 {
		t.Fatalf("no write without entry, got %d", n)
	}
}

// Verhalten: Ein Stream des alten Zertifikats endet, sobald der Store die
// Übernahme meldet (revoked); ein Stream des neuen läuft weiter.
func TestOldCertStreamEndsAfterPromotion(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true, recheck: time.Hour})
	old := e.inviteCert(t, "anna", testDevice)
	ctx, _ := longCtx(t)
	oldStream := e.openInviteStream(t, old, ctx)
	n, _, err := e.renew(t, old)
	if err != nil {
		t.Fatal(err)
	}
	newStream := e.openInviteStream(t, n, ctx) // promotes
	e.sec.EndStaleStreams(testDevice, certSHA256(n))
	wantRevoked(t, recvUntilError(oldStream))
	receives(t, newStream, 3)
}

// Verhalten: Die Meldung „gültiges Zertifikat ist jetzt X“ beendet nur
// Streams anderer Zertifikate; der Stream mit X überlebt, auch wenn die
// Meldung mehrfach kommt. Ohne gültiges Zertifikat ("") enden alle.
func TestNewCertStreamSurvivesPromotion(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true, recheck: time.Hour})
	old := e.inviteCert(t, "anna", testDevice)
	n, _, err := e.renew(t, old)
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ := longCtx(t)
	s := e.openInviteStream(t, n, ctx)
	e.sec.EndStaleStreams(testDevice, certSHA256(n))
	e.sec.EndStaleStreams(testDevice, certSHA256(n))
	receives(t, s, 3)
	if c := e.sec.Streams.count(); c != 1 {
		t.Fatalf("the surviving stream must stay registered, got %d", c)
	}
	e.sec.EndStaleStreams(testDevice, "")
	wantRevoked(t, recvUntilError(s))
}

// Verhalten: Verlängern und Übernehmen schreiben je eine Audit-Zeile mit
// user=invite:<person>, den ersten 8 Zeichen der Kennung, der Aktion und dem
// Ergebnis; nie die ganze Kennung, nie Fingerabdrücke, nie die CSR.
func TestRenewAuditLines(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	old := e.inviteCert(t, "anna", testDevice)
	n, _, err := e.renew(t, old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.client(t, &n).GetPulse(noToken(t), &kubepulsev1.GetPulseRequest{}); err != nil {
		t.Fatal(err)
	}
	e.clockOffset.Store(int64(-20 * day))
	_, _, _ = e.renew(t, n) // too early: a refused renewal line
	logs := e.logs.String()
	count := func(action, result string) int {
		k := 0
		for _, line := range strings.Split(logs, "\n") {
			if strings.Contains(line, "audit=true") && strings.Contains(line, "action="+action) &&
				strings.Contains(line, "user=invite:anna") && strings.Contains(line, "device="+testDevice[:8]) &&
				strings.Contains(line, "result="+result) {
				k++
			}
		}
		return k
	}
	if count("renew", "OK") != 1 || count("promote", "OK") != 1 || count("renew", "FailedPrecondition") != 1 {
		t.Errorf("want one renew OK, one promote OK and one refused renew line:\n%s", logs)
	}
	for _, secret := range []string{testDevice, certSHA256(old), certSHA256(n)} {
		if strings.Contains(logs, secret) {
			t.Errorf("audit leaks %q:\n%s", secret, logs)
		}
	}
}

// Verhalten: Eine kaputte oder leere CSR ergibt InvalidArgument mit fester
// Meldung, kein Schreiben, kein Zertifikat.
func TestRenewInvalidCSR(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.inviteCert(t, "anna", testDevice)
	for name, csr := range map[string][]byte{"empty": nil, "garbage": []byte("not a csr")} {
		resp, err := e.client(t, &c).RenewDevice(noToken(t), &kubepulsev1.RenewDeviceRequest{CsrDer: csr})
		if code(err) != codes.InvalidArgument || status.Convert(err).Message() != "invalid certificate signing request" {
			t.Fatalf("%s CSR: want InvalidArgument with the fixed message, got %v", name, err)
		}
		wantNoCert(t, resp)
	}
	if n := e.entries.writes(); n != 0 {
		t.Fatalf("no write for an invalid CSR, got %d", n)
	}
}

// Verhalten: Nach einem erfolgreichen Verlängern bekommt dasselbe Gerät 10
// Minuten lang ResourceExhausted, ohne Signatur und ohne Schreiben; danach
// geht es wieder und ersetzt das ausstehende Zertifikat.
func TestRenewRateLimitedPerDevice(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	old := e.inviteCert(t, "anna", testDevice)
	if _, _, err := e.renew(t, old); err != nil {
		t.Fatal(err)
	}
	signs, writes := e.signs.Load(), e.entries.writes()
	pending := e.entries.get(testDevice).PendingCertSHA256
	e.clockOffset.Store(int64(renewEvery - time.Second))
	_, resp, err := e.renew(t, old)
	if code(err) != codes.ResourceExhausted {
		t.Fatalf("second renewal within 10 minutes: want ResourceExhausted, got %v", err)
	}
	wantNoCert(t, resp)
	if e.signs.Load() != signs || e.entries.writes() != writes || e.entries.get(testDevice).PendingCertSHA256 != pending {
		t.Fatal("a refused renewal must neither sign nor write")
	}
	e.clockOffset.Store(int64(renewEvery))
	n, _, err := e.renew(t, old)
	if err != nil {
		t.Fatalf("after 10 minutes: want renewed, got %v", err)
	}
	if got := e.entries.get(testDevice).PendingCertSHA256; got != certSHA256(n) {
		t.Fatalf("pending must be replaced, got %q", got)
	}
}

// Verhalten: Die Grenze gilt je Geräte-Kennung: ein anderes Gerät (auch
// derselben Person) verlängert sofort.
func TestRenewLimitDoesNotAffectOtherDevice(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	a := e.inviteCert(t, "anna", testDevice)
	b := e.inviteCert(t, "anna", otherDevice)
	if _, _, err := e.renew(t, a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.renew(t, b); err != nil {
		t.Fatalf("other device must not be limited: %v", err)
	}
}

// Verhalten: Ein gescheitertes Verlängern (Schreibfehler, Konflikt) startet
// die Grenze nicht: der nächste Versuch geht sofort.
func TestFailedRenewDoesNotStartLimit(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.inviteCert(t, "anna", testDevice)
	for _, fail := range []error{errors.New("etcdserver: request timed out"), invite.ErrConflict} {
		e.entries.setUpdErr(fail)
		if _, _, err := e.renew(t, c); err == nil {
			t.Fatalf("%v: renewal must fail", fail)
		}
	}
	e.entries.setUpdErr(nil)
	if _, _, err := e.renew(t, c); err != nil {
		t.Fatalf("after failed renewals the next one must go through: %v", err)
	}
}

// Verhalten: Ein frisches Zertifikat, das der gefundene Eintrag (noch) nicht
// nennt, bekommt beim Öffnen eines Streams und bei der Nachprüfung
// Unavailable (nicht revoked); das Audit nennt den Grund.
func TestInviteFreshCertNotYetVisibleStreamUnavailable(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: 100 * time.Millisecond})
	c := e.freshInviteCert(t, "anna", testDevice)
	ctx, _ := longCtx(t)
	stream := e.openInviteStream(t, c, ctx)
	inv := e.entries.get(testDevice)
	inv.CertSHA256 = certSHA256(e.pki.ClientCertWithURIs(t, authtest.InviteURIs("anna", testDevice)...))
	e.entries.set(inv)
	if err := recvUntilError(stream); code(err) != codes.Unavailable {
		t.Fatalf("recheck: want Unavailable, got %v", err)
	}
	s, err := e.client(t, &c).WatchPulse(noToken(t), &kubepulsev1.WatchPulseRequest{})
	if err == nil {
		_, err = s.Recv()
	}
	if code(err) != codes.Unavailable {
		t.Fatalf("stream open: want Unavailable, got %v", err)
	}
	if !strings.Contains(e.logs.String(), "certificate not yet visible") {
		t.Errorf("audit misses the reason:\n%s", e.logs)
	}
}

// --- fix round 1 ---

// Verhalten: Eine CSR mit dem Schlüssel des vorgezeigten Zertifikats wird
// abgelehnt (InvalidArgument, feste Meldung, eigener Audit-Grund), vor dem
// Signieren und ohne die 10-Minuten-Grenze zu berühren.
func TestRenewRejectsSameKey(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.inviteCert(t, "anna", testDevice)
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, c.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := e.client(t, &c).RenewDevice(noToken(t), &kubepulsev1.RenewDeviceRequest{CsrDer: csr})
	if code(err) != codes.InvalidArgument || status.Convert(err).Message() != "renewal needs a new key" {
		t.Fatalf("same key: want InvalidArgument 'renewal needs a new key', got %v", err)
	}
	wantNoCert(t, resp)
	if e.signs.Load() != 0 || e.entries.writes() != 0 {
		t.Fatalf("same key: no signature and no write, got %d and %d", e.signs.Load(), e.entries.writes())
	}
	if !strings.Contains(e.logs.String(), "reason=\"csr reuses the current key\"") {
		t.Errorf("audit misses its own reason:\n%s", e.logs)
	}
	if _, _, err := e.renew(t, c); err != nil {
		t.Fatalf("the refused call must not start the limit: %v", err)
	}
}

// Verhalten: Die Audit-Zeile des Verlängerns sagt, ob ein ausstehendes
// Zertifikat überschrieben wurde (replaced_pending=true/false).
func TestRenewAuditReplacedPending(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.inviteCert(t, "anna", testDevice)
	if _, _, err := e.renew(t, c); err != nil {
		t.Fatal(err)
	}
	e.clockOffset.Store(int64(renewEvery + time.Minute))
	if _, _, err := e.renew(t, c); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(e.logs.String(), "\n") {
		if strings.Contains(line, "action=renew") && strings.Contains(line, "result=OK") {
			lines = append(lines, line)
		}
	}
	if len(lines) != 2 || !strings.Contains(lines[0], "replaced_pending=false") || !strings.Contains(lines[1], "replaced_pending=true") {
		t.Fatalf("want replaced_pending=false then true, got:\n%s", strings.Join(lines, "\n"))
	}
}

// Verhalten: N gleichzeitige Verlängerungen desselben Geräts auf einer
// Replika: genau ein Zertifikat (genau eine Signatur), die übrigen
// ResourceExhausted oder Aborted, nie zwei Erfolge.
func TestParallelRenewsOnlyOneSucceeds(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.inviteCert(t, "anna", testDevice)
	const n = 6
	gate := make(chan struct{})
	e.signGate.Store(&gate)
	type result struct {
		ok   bool
		code codes.Code
	}
	results := make(chan result, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := e.renew(t, c)
			results <- result{ok: err == nil, code: code(err)}
		}()
	}
	go func() { // release the signatures once all calls overlap (or time out)
		waitUntil(2*time.Second, func() bool { return e.signs.Load() >= n })
		close(gate)
	}()
	wg.Wait()
	close(results)
	ok := 0
	for r := range results {
		switch {
		case r.ok:
			ok++
		case r.code != codes.ResourceExhausted && r.code != codes.Aborted:
			t.Errorf("parallel renewal: want ResourceExhausted or Aborted, got %v", r.code)
		}
	}
	if ok != 1 || e.signs.Load() != 1 {
		t.Fatalf("want exactly one renewal and one signature, got %d renewals and %d signatures", ok, e.signs.Load())
	}
}

// Verhalten: Ist der Eintrag beim Schreiben weg (NotFound, kein Konflikt),
// gibt es kein Zertifikat (Unavailable).
func TestRenewWriteNotFoundReturnsNoCertificate(t *testing.T) {
	e := newSecureEnv(t, envOpts{renew: true})
	c := e.inviteCert(t, "anna", testDevice)
	e.entries.mu.Lock()
	e.entries.beforeUpdate = func() { e.entries.remove(testDevice) }
	e.entries.mu.Unlock()
	_, resp, err := e.renew(t, c)
	if code(err) != codes.Unavailable {
		t.Fatalf("entry deleted during renewal: want Unavailable, got %v", err)
	}
	wantNoCert(t, resp)
}

// Verhalten: Der Puls reicht die CVE-Funde an die App weiter. Zurückgezogene
// Funde bleiben beim Agenten, der API-Server hat nodes=0, und nur https-Links
// kommen an.
func TestPulseMapsCVE(t *testing.T) {
	listTime := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	p := pulse.Pulse{Timestamp: time.Now(), CVE: pulse.CVECheck{
		State: pulse.CVEOK, ListTime: listTime,
		Findings: []cve.Finding{
			{ID: "CVE-2026-1", Component: "kubernetes", Severity: cve.High,
				Current: []cve.VersionCount{{Version: "v1.30.1", Nodes: 0}, {Version: "v1.30.0", Nodes: 3}},
				Fixed:   []string{"1.30.5"}, URL: "https://example.org/cve", Managed: true},
			{ID: "CVE-2026-2", Component: "kubernetes", Severity: cve.Low, Withdrawn: true},
			{ID: "CVE-2026-3\x1b[31m", Component: "kubernetes", Severity: cve.Critical,
				URL: "javascript:alert(1)"},
		},
	}}
	got := toProto(p, time.Second).Cve
	if got == nil || got.State != kubepulsev1.CveState_CVE_STATE_OK || !got.ListTime.AsTime().Equal(listTime) {
		t.Fatalf("cve header: %+v", got)
	}
	if len(got.Vulnerabilities) != 2 {
		t.Fatalf("withdrawn must be dropped, got %d: %+v", len(got.Vulnerabilities), got.Vulnerabilities)
	}
	v := got.Vulnerabilities[0]
	if v.Id != "CVE-2026-1" || v.Component != "kubernetes" || v.Severity != kubepulsev1.CveSeverity_CVE_SEVERITY_HIGH ||
		v.Url != "https://example.org/cve" || !v.Managed || len(v.FixedVersions) != 1 || v.FixedVersions[0] != "1.30.5" {
		t.Errorf("vulnerability: %+v", v)
	}
	if len(v.Current) != 2 || v.Current[0].Version != "v1.30.1" || v.Current[0].Nodes != 0 || v.Current[1].Nodes != 3 {
		t.Errorf("current: %+v", v.Current)
	}
	w := got.Vulnerabilities[1]
	if w.Id != "CVE-2026-3[31m" || w.Url != "" || w.Severity != kubepulsev1.CveSeverity_CVE_SEVERITY_CRITICAL {
		t.Errorf("sanitising: %+v", w)
	}
}

// Verhalten: Ohne Push kommt der Zustand an, ohne Liste und ohne Funde; ein
// leerer CVE-Zustand (alter Puls) bleibt unset.
func TestPulseCVEStates(t *testing.T) {
	if toProto(pulse.Pulse{}, time.Second).Cve != nil {
		t.Error("zero CVECheck must stay unset")
	}
	got := toProto(pulse.Pulse{CVE: pulse.CVECheck{State: pulse.CVENoPush}}, time.Second).Cve
	if got == nil || got.State != kubepulsev1.CveState_CVE_STATE_NO_PUSH || got.ListTime != nil || len(got.Vulnerabilities) != 0 {
		t.Errorf("no push: %+v", got)
	}
}

// Verhalten: Eine riesige CVE-Liste sprengt den Puls nicht. Je Fund gelten
// Obergrenzen, die Reihenfolge bleibt, und die Gesamtzahl nennt, was fehlt.
func TestPulseCapsCVE(t *testing.T) {
	long := strings.Repeat("x", 5000)
	var fs []cve.Finding
	for i := 0; i < 10000; i++ {
		f := cve.Finding{ID: "CVE-" + long, Component: long, Severity: cve.High, URL: "https://example.org/" + long}
		if i == 0 {
			f.ID = "first"
		}
		if i%10 == 9 {
			f.Withdrawn = true
		}
		for j := 0; j < 100; j++ {
			f.Current = append(f.Current, cve.VersionCount{Version: long, Nodes: j})
			f.Fixed = append(f.Fixed, long)
		}
		fs = append(fs, f)
	}
	got := toProto(pulse.Pulse{CVE: pulse.CVECheck{State: pulse.CVEOK, Findings: fs}}, time.Second)
	if got.Cve.VulnerabilitiesTotal != 9000 {
		t.Errorf("total: %d", got.Cve.VulnerabilitiesTotal)
	}
	if len(got.Cve.Vulnerabilities) != 50 || got.Cve.Vulnerabilities[0].Id != "first" {
		t.Fatalf("findings: %d", len(got.Cve.Vulnerabilities))
	}
	v := got.Cve.Vulnerabilities[0]
	if len(v.Current) != 20 || len(v.FixedVersions) != 10 {
		t.Errorf("current %d fixed %d", len(v.Current), len(v.FixedVersions))
	}
	b, err := proto.Marshal(got)
	if err != nil || len(b) > 1<<20 {
		t.Errorf("size %d err %v", len(b), err)
	}
}

// Verhalten: Links mit Zugangsdaten (user:pass@) kommen nicht an.
func TestCVEURLRejectsUserinfo(t *testing.T) {
	if got := cveURL("https://user:pw@example.org/x"); got != "" {
		t.Errorf("got %q", got)
	}
	if got := cveURL("https://example.org/x"); got == "" {
		t.Error("plain https dropped")
	}
}

// Verhalten: Node-Einträge im Verlauf bekommen nur Apps zu sehen, die sie
// ausdrücklich anfordern; ältere Apps (ohne Feld) sehen nur Ampel-Wechsel.
func TestListEventsNodeEntriesOnlyOnRequest(t *testing.T) {
	store := &pulse.Store{}
	t0 := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	store.Set(pulse.Pulse{Timestamp: t0, Status: pulse.StatusGreen})
	store.Set(pulse.Pulse{Timestamp: t0.Add(time.Minute), Status: pulse.StatusGreen,
		NodeChanges: []pulse.NodeChange{{Kind: "joined", Name: "node-3", At: t0.Add(time.Minute)}}})
	client := startTestServer(t, store)

	resp, err := client.ListEvents(context.Background(), &kubepulsev1.ListEventsRequest{})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(resp.GetEvents()) != 1 || resp.GetEvents()[0].GetNodeEvent() != nil {
		t.Fatalf("without the flag want only the start entry, got %v", resp.GetEvents())
	}
	resp, err = client.ListEvents(context.Background(), &kubepulsev1.ListEventsRequest{IncludeNodeEvents: true})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(resp.GetEvents()) != 2 || resp.GetEvents()[0].GetNodeEvent().GetName() != "node-3" {
		t.Fatalf("with the flag want the node entry too, got %v", resp.GetEvents())
	}
}

// Verhalten: Ein laufendes Plattform-Update kommt mit Beginn und Zählern im
// Puls an; ohne Update bleibt das Feld ungesetzt.
func TestPlatformUpdateToProto(t *testing.T) {
	if got := toProto(pulse.Pulse{}, time.Second).GetPlatformUpdate(); got != nil {
		t.Errorf("without update: want nil, got %v", got)
	}
	nt := time.Date(2026, 12, 22, 17, 21, 0, 0, time.UTC)
	got := toProto(pulse.Pulse{PlatformUpdate: &pulse.PlatformUpdate{Since: nt, Done: 3, Total: 14}}, time.Second).GetPlatformUpdate()
	if got == nil {
		t.Fatal("platform update missing")
	}
	if !got.GetSince().AsTime().Equal(nt) || got.GetNodesDone() != 3 || got.GetNodesTotal() != 14 {
		t.Errorf("got %v, want since %v 3/14", got, nt)
	}
}
