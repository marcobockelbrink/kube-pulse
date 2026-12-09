package pulse

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func at10(h int) time.Time { return time.Date(2026, 12, 8, h, 0, 0, 0, time.UTC) }

// Behavior: a ready sibling that runs longer than this replica extends the
// covered period back to the sibling's start.
func TestHistoryCoveredSinceUsesOldestReadyPeer(t *testing.T) {
	now := at10(12)
	s := storeAt(&now)
	s.Set(Pulse{Timestamp: at10(10), Status: StatusGreen})
	s.SetPeersSince(at10(8))
	if got := s.History(time.Time{}).CoveredSince; !got.Equal(at10(8)) {
		t.Fatalf("CoveredSince = %v, want %v", got, at10(8))
	}
}

// Behavior: a sibling that started later does not shorten the covered period.
func TestHistoryCoveredSinceIgnoresLaterPeer(t *testing.T) {
	now := at10(12)
	s := storeAt(&now)
	s.Set(Pulse{Timestamp: at10(10), Status: StatusGreen})
	s.SetPeersSince(at10(11))
	if got := s.History(time.Time{}).CoveredSince; !got.Equal(at10(10)) {
		t.Fatalf("CoveredSince = %v, want %v", got, at10(10))
	}
}

// Behavior: without any peer information the covered period starts with the
// own first pulse.
func TestHistoryCoveredSinceWithoutPeers(t *testing.T) {
	now := at10(12)
	s := storeAt(&now)
	s.Set(Pulse{Timestamp: at10(10), Status: StatusGreen})
	if got := s.History(time.Time{}).CoveredSince; !got.Equal(at10(10)) {
		t.Fatalf("CoveredSince = %v, want %v", got, at10(10))
	}
}

// Behavior: after the 200-entry cap dropped entries, TruncatedBefore is the
// time of the newest dropped entry.
func TestHistoryTruncatedBeforeAfterCap(t *testing.T) {
	now := t0.Add(24 * time.Hour)
	s := storeAt(&now)
	for i := 0; i < 201; i++ {
		st := StatusGreen
		if i%2 == 1 {
			st = StatusYellow
		}
		s.Set(at(time.Duration(i)*time.Second, st))
	}
	h := s.History(time.Time{})
	if !h.TruncatedBefore.Equal(t0) {
		t.Fatalf("TruncatedBefore = %v, want newest dropped %v", h.TruncatedBefore, t0)
	}
}

// Behavior: TruncatedBefore is only set once something was dropped for age,
// and then it is the time of the newest dropped entry.
func TestHistoryTruncatedBeforeAfterAgePrune(t *testing.T) {
	now := t0
	s := storeAt(&now)
	s.Set(at(0, StatusGreen))
	s.Set(at(time.Hour, StatusRed))
	if h := s.History(time.Time{}); !h.TruncatedBefore.IsZero() {
		t.Fatalf("nothing dropped yet, TruncatedBefore = %v, want zero", h.TruncatedBefore)
	}
	now = t0.Add(8 * 24 * time.Hour)
	h := s.History(time.Time{})
	if want := t0.Add(time.Hour); !h.TruncatedBefore.Equal(want) {
		t.Fatalf("all dropped: TruncatedBefore = %v, want newest dropped %v", h.TruncatedBefore, want)
	}
}

// Behavior: a change after a quiet week must not move TruncatedBefore past
// entries the app already had: only the entry that aged out counts.
func TestHistoryTruncatedBeforeNotMovedByLaterChange(t *testing.T) {
	now := t0
	s := storeAt(&now)
	s.Set(at(0, StatusGreen))
	now = t0.Add(8 * 24 * time.Hour)
	s.History(time.Time{}) // the app fetches; the first entry is pruned
	later := t0.Add(8*24*time.Hour + time.Hour)
	now = later
	s.Set(Pulse{Timestamp: later, Status: StatusRed})
	h := s.History(time.Time{})
	if !h.TruncatedBefore.Equal(t0) {
		t.Fatalf("TruncatedBefore = %v, want newest dropped %v, not the later change %v", h.TruncatedBefore, t0, later)
	}
}

func readyPod(started time.Time, ready bool) corev1.Pod {
	c := corev1.ConditionFalse
	if ready {
		c = corev1.ConditionTrue
	}
	return corev1.Pod{Status: corev1.PodStatus{
		Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: c}},
		ContainerStatuses: []corev1.ContainerStatus{{Name: AgentContainerName, State: corev1.ContainerState{
			Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(started)}}}},
	}}
}

// Behavior: a pod that is not ready is ignored, even if it started earlier.
func TestPeersSinceSkipsNotReady(t *testing.T) {
	pods := []corev1.Pod{readyPod(at10(6), false), readyPod(at10(9), true)}
	if got := PeersSince(pods); !got.Equal(at10(9)) {
		t.Fatalf("PeersSince = %v, want %v", got, at10(9))
	}
}

// Behavior: no pods, or none running, gives the zero time.
func TestPeersSinceEmpty(t *testing.T) {
	if got := PeersSince(nil); !got.IsZero() {
		t.Fatalf("PeersSince(nil) = %v, want zero", got)
	}
	p := readyPod(at10(9), true)
	p.Status.ContainerStatuses[0].State = corev1.ContainerState{}
	if got := PeersSince([]corev1.Pod{p}); !got.IsZero() {
		t.Fatalf("PeersSince(not running) = %v, want zero", got)
	}
}

// Behavior: the agent container is found by name even if a sidecar is sorted
// before it.
func TestPeersSinceFindsAgentContainerByName(t *testing.T) {
	p := readyPod(at10(9), true)
	p.Status.ContainerStatuses = []corev1.ContainerStatus{
		{Name: "a-sidecar", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(at10(7))}}},
		{Name: AgentContainerName, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(at10(9))}}},
	}
	if got := PeersSince([]corev1.Pod{p}); !got.Equal(at10(9)) {
		t.Fatalf("PeersSince = %v, want %v", got, at10(9))
	}
}
