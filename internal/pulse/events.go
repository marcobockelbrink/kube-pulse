package pulse

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"time"
)

const (
	// MaxEvents caps the in-memory history of traffic-light changes.
	MaxEvents = 200
	// MaxNodeEvents caps how many of them are entries about the node list, so
	// a flapping autoscaler cannot push out the traffic-light changes.
	MaxNodeEvents = 100
	// MaxEventAge is how long a change stays in the history.
	MaxEventAge = 7 * 24 * time.Hour
	// eventIDLen is the length of an event id in hex characters (128 bits).
	eventIDLen = 32
)

// Event is a change of the traffic light, seen by this agent replica. The
// first pulse after start yields an event with From == 0 (unspecified).
// Reasons are copied from the pulse, so they carry its limits and sanitising.
type Event struct {
	ID            string
	Time          time.Time
	From, To      Status
	NotReadyNodes []NotReadyNode
	CrashingPods  []CrashingPod
	PodsCrashing  int
	StuckPods     []StuckPod
	PodsStuck     int
	// Node is set for an entry about the node list (lost, removed, joined);
	// such an entry has From == To == the status at that time.
	Node *NodeChange
}

// newEvent builds the event for a change to p's status and copies the
// reasons, so the history never shares memory with the pulse.
func newEvent(from Status, p Pulse) Event {
	e := Event{
		Time:          p.Timestamp,
		From:          from,
		To:            p.Status,
		NotReadyNodes: append([]NotReadyNode(nil), p.NotReadyNodes...),
		CrashingPods:  append([]CrashingPod(nil), p.CrashingPods...),
		PodsCrashing:  p.PodsCrashing,
		StuckPods:     append([]StuckPod(nil), p.StuckPods...),
		PodsStuck:     p.PodsStuck,
	}
	// The history names what was wrong; container and image stay in the
	// pulse only, so 200 entries remain small.
	for i := range e.CrashingPods {
		e.CrashingPods[i].Container, e.CrashingPods[i].Image = "", ""
	}
	for i := range e.StuckPods {
		e.StuckPods[i].Container, e.StuckPods[i].Image = "", ""
	}
	e.ID = eventID(e)
	return e
}

func (e Event) clone() Event {
	e.NotReadyNodes = append([]NotReadyNode(nil), e.NotReadyNodes...)
	e.CrashingPods = append([]CrashingPod(nil), e.CrashingPods...)
	e.StuckPods = append([]StuckPod(nil), e.StuckPods...)
	if e.Node != nil {
		n := *e.Node
		e.Node = &n
	}
	return e
}

// newNodeEvent builds the entry for a change of the node list in the round of
// p. The traffic light did not change because of it, so From and To both are
// the status of p.
func newNodeEvent(p Pulse, c NodeChange) Event {
	e := Event{Time: p.Timestamp, From: p.Status, To: p.Status, Node: &c}
	e.ID = eventID(e)
	return e
}

// eventID hashes time, colors and reasons. Every field is length-prefixed, so
// different field contents can never produce the same byte stream.
func eventID(e Event) string {
	h := sha256.New()
	writeInt(h, e.Time.UnixNano())
	writeInt(h, int64(e.From))
	writeInt(h, int64(e.To))
	writeInt(h, int64(e.PodsCrashing))
	writeInt(h, int64(len(e.NotReadyNodes)))
	for _, n := range e.NotReadyNodes {
		writeString(h, n.Name)
		writeTime(h, n.Since)
		writeString(h, n.Reason)
		writeInt(h, int64(n.State))
	}
	writeInt(h, int64(len(e.CrashingPods)))
	for _, c := range e.CrashingPods {
		writeString(h, c.Namespace)
		writeString(h, c.Name)
		writeInt(h, int64(c.Restarts))
		writeTime(h, c.Since)
	}
	writeInt(h, int64(e.PodsStuck))
	writeInt(h, int64(len(e.StuckPods)))
	for _, s := range e.StuckPods {
		writeString(h, s.Namespace)
		writeString(h, s.Name)
		writeString(h, s.Reason)
		writeTime(h, s.Since)
	}
	if e.Node != nil {
		h.Write([]byte{1})
		writeString(h, e.Node.Kind)
		writeString(h, e.Node.Name)
		writeString(h, string(e.Node.Reason))
	} else {
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:eventIDLen]
}

func writeInt(h hash.Hash, v int64) {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(v))
	_, _ = h.Write(b[:])
}

func writeString(h hash.Hash, s string) {
	writeInt(h, int64(len(s)))
	_, _ = h.Write([]byte(s))
}

// writeTime hashes the zero time distinctly from any real instant.
func writeTime(h hash.Hash, t time.Time) {
	if t.IsZero() {
		_, _ = h.Write([]byte{0})
		return
	}
	_, _ = h.Write([]byte{1})
	writeInt(h, t.UnixNano())
}
