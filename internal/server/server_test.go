package server

import (
	"bytes"
	"context"
	"net"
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
	}
	fields := (&kubepulsev1.Pulse{}).ProtoReflect().Descriptor().Fields()
	for name, num := range want {
		f := fields.ByName(protoreflect.Name(name))
		if f == nil || int(f.Number()) != num {
			t.Errorf("field %s: want number %d, got %v", name, num, f)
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
		&kubepulsev1.ListEventsRequest{}:  {"since": 1},
		&kubepulsev1.ListEventsResponse{}: {"events": 1, "recording_since": 2, "covered_since": 3, "truncated_before": 4},
		&kubepulsev1.PulseEvent{}: {"id": 1, "time": 2, "from": 3, "to": 4, "not_ready_nodes": 5,
			"crashing_pods": 6, "pods_crashing": 7},
		&kubepulsev1.NotReadyNode{}: {"name": 1, "since": 2, "reason": 3},
		&kubepulsev1.CrashingPod{}:  {"namespace": 1, "name": 2, "restarts": 3, "since": 4},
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
