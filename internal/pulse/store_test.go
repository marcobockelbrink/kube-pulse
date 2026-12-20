package pulse

import (
	"fmt"
	"testing"
	"time"
)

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

// Verhalten: Node-Einträge belegen höchstens 100 der Plätze; darüber fliegt
// der älteste Node-Eintrag, Status-Einträge bleiben.
func TestStoreNodeEntriesCapped(t *testing.T) {
	var s Store
	t0 := time.Now().Add(-time.Hour)
	for i := 0; i < 150; i++ {
		p := Pulse{Status: StatusGreen, Timestamp: t0.Add(time.Duration(i) * time.Second)}
		p.NodeChanges = []NodeChange{{Kind: "joined", Name: fmt.Sprintf("n%03d", i), At: p.Timestamp}}
		s.Set(p)
	}
	for i := 0; i < 10; i++ {
		st := StatusRed
		if i%2 == 1 {
			st = StatusGreen
		}
		s.Set(Pulse{Status: st, Timestamp: t0.Add(time.Duration(200+i) * time.Second)})
	}
	nodes, status := 0, 0
	var oldest string
	for _, e := range s.History(time.Time{}).Events {
		if e.Node != nil {
			nodes++
			oldest = e.Node.Name
		} else {
			status++
		}
	}
	if nodes != 100 || status != 11 || oldest != "n050" {
		t.Fatalf("nodes=%d status=%d oldest=%s", nodes, status, oldest)
	}
}
