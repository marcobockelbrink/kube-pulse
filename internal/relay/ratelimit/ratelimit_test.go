package ratelimit

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

func TestDailyAllowsUpToLimit(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	d := NewDaily(5, 100, c.now)
	for i := 0; i < 5; i++ {
		if !d.Allow("a") {
			t.Fatalf("call %d denied", i+1)
		}
	}
	if d.Allow("a") {
		t.Fatal("6th call allowed")
	}
	if !d.Allow("b") {
		t.Fatal("other key denied")
	}
}

func TestDailyResetsNextDay(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 9, 23, 59, 0, 0, time.UTC)}
	d := NewDaily(1, 100, c.now)
	if !d.Allow("a") || d.Allow("a") {
		t.Fatal("limit 1 not enforced")
	}
	c.set(time.Date(2026, 12, 10, 0, 1, 0, 0, time.UTC))
	if !d.Allow("a") {
		t.Fatal("not reset on next day")
	}
}

func TestDailyFailsClosedWhenFull(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	d := NewDaily(5, 2, c.now)
	if !d.Allow("a") || !d.Allow("b") {
		t.Fatal("first keys denied")
	}
	if d.Allow("c") {
		t.Fatal("new key allowed although table is full")
	}
	if !d.Allow("a") {
		t.Fatal("known key denied")
	}
}

func TestDailyConcurrent(t *testing.T) {
	d := NewDaily(1000, 1000, time.Now)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				d.Allow(fmt.Sprint(i % 5))
			}
		}(i)
	}
	wg.Wait()
}

func TestDailyExhaustedDoesNotCount(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	d := NewDaily(2, 100, c.now)
	if d.Exhausted("a") {
		t.Fatal("fresh key exhausted")
	}
	d.Allow("a")
	if d.Exhausted("a") {
		t.Fatal("exhausted after 1 of 2")
	}
	d.Allow("a")
	if !d.Exhausted("a") {
		t.Fatal("not exhausted after 2 of 2")
	}
	c.set(time.Date(2026, 12, 10, 0, 0, 1, 0, time.UTC))
	if d.Exhausted("a") {
		t.Fatal("still exhausted next day")
	}
}
