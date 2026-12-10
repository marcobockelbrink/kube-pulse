package deliver

import (
	"context"
	"errors"
	"testing"
)

func TestRouterPicksSenderByPlatform(t *testing.T) {
	ios, android := &Fake{}, &Fake{}
	r := Router{"ios": ios, "android": android}
	m := Message{ClusterID: "c1", Status: "red", Details: "d"}
	if err := r.Send(context.Background(), "android", "tok", m); err != nil {
		t.Fatal(err)
	}
	if len(ios.Calls()) != 0 {
		t.Fatalf("ios got %d calls, want 0", len(ios.Calls()))
	}
	calls := android.Calls()
	if len(calls) != 1 || calls[0].Platform != "android" || calls[0].Token != "tok" || calls[0].Message != m {
		t.Fatalf("android calls = %+v", calls)
	}
}

func TestRouterUnknownPlatformRejected(t *testing.T) {
	r := Router{"ios": &Fake{}}
	err := r.Send(context.Background(), "android", "tok", Message{})
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("err = %v, want ErrRejected", err)
	}
}

func TestRouterHas(t *testing.T) {
	r := Router{"ios": &Fake{}}
	if !r.Has("ios") || r.Has("android") || r.Has("") {
		t.Fatal("Has reports wrong platforms")
	}
	var empty Router
	if empty.Has("ios") {
		t.Fatal("nil router has no platforms")
	}
}

func TestConfigErrorIsRetried(t *testing.T) {
	if !errors.Is(ErrConfig, ErrUnavailable) {
		t.Fatal("ErrConfig must wrap ErrUnavailable so alerts are retried")
	}
}
