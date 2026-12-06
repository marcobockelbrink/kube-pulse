package pulse

import "testing"

func TestStoreEmpty(t *testing.T) {
	var s Store
	if _, ok := s.Get(); ok {
		t.Error("expected no pulse in empty store")
	}
}

func TestStoreSetGet(t *testing.T) {
	var s Store
	s.Set(Pulse{PodsTotal: 3, NodesReady: 1})
	p, ok := s.Get()
	if !ok || p.PodsTotal != 3 || p.NodesReady != 1 {
		t.Errorf("unexpected pulse: %+v ok=%v", p, ok)
	}
	s.Set(Pulse{PodsTotal: 7})
	p, _ = s.Get()
	if p.PodsTotal != 7 {
		t.Errorf("expected latest pulse, got %+v", p)
	}
}
