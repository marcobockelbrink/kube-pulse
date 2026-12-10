package server

import (
	"context"
	"errors"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/kubemobadmin/kube-pulse/internal/version"
)

const (
	// protocolHeader carries the app's protocol level (decimal). Apps that
	// predate it send nothing and count as level 1.
	protocolHeader = "kp-protocol"
	// minAppLevelTrailer tells a too old app which level it needs.
	minAppLevelTrailer = "kp-min-app-level"
	// maxProtocolLevel bounds the accepted value; anything above is a
	// broken app, not a very new one.
	maxProtocolLevel = 1000000
)

// Fixed status messages, also the audit reasons. They never carry the
// value the app sent.
const (
	msgAppTooOld   = "app_too_old"
	msgBadProtocol = "bad_protocol"
)

// effectiveMinApp returns minApp, or version.MinAppLevel when unset.
func effectiveMinApp(minApp int) int {
	if minApp <= 0 {
		return version.MinAppLevel
	}
	return minApp
}

// checkAppLevel checks the app's kp-protocol metadata against minApp.
// Missing = level 1. Several values, or anything but a plain decimal in
// 1..maxProtocolLevel, is InvalidArgument "bad_protocol" so a broken app
// stands out instead of passing as level 1. Below minApp is
// FailedPrecondition "app_too_old". nil means the app may proceed.
func checkAppLevel(md metadata.MD, minApp int) error {
	level := 1
	if v := md.Get(protocolHeader); len(v) > 0 {
		n, ok := parseLevel(v)
		if !ok {
			return status.Error(codes.InvalidArgument, msgBadProtocol)
		}
		level = n
	}
	if level < minApp {
		return status.Error(codes.FailedPrecondition, msgAppTooOld)
	}
	return nil
}

// parseLevel accepts exactly one value of 1 to 7 ASCII digits (no sign,
// no spaces) in 1..maxProtocolLevel.
func parseLevel(v []string) (int, bool) {
	if len(v) != 1 || len(v[0]) == 0 || len(v[0]) > 7 {
		return 0, false
	}
	for _, r := range v[0] {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(v[0])
	if err != nil || n < 1 || n > maxProtocolLevel {
		return 0, false
	}
	return n, true
}

// rejectOldApp checks the caller's protocol level against minApp (0 =
// version.MinAppLevel). A too old app gets the minimum level as trailer
// via setTrailer. The returned status error (nil = proceed) carries only the
// fixed message, which doubles as the audit reason.
func rejectOldApp(ctx context.Context, minApp int, setTrailer func(metadata.MD)) error {
	md, _ := metadata.FromIncomingContext(ctx)
	minApp = effectiveMinApp(minApp)
	err := checkAppLevel(md, minApp)
	if status.Code(err) == codes.FailedPrecondition {
		setTrailer(metadata.Pairs(minAppLevelTrailer, strconv.Itoa(minApp)))
	}
	return err
}

// auditReason is the audit reason of a rejection from rejectOldApp.
func auditReason(err error) error {
	return errors.New(status.Convert(err).Message())
}
