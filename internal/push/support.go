package push

import (
	"log/slog"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/k8srelease"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

// sealSupport is a variable so tests can force a seal error.
var sealSupport = pushproto.SealSupport

// supportSwitchAt is the time of day (UTC) at which a step begins; at midnight
// the notification would arrive in the middle of the night.
const supportSwitchAt = 8 * time.Hour

// supportStep returns the current step before the end of support: "60" and
// "14" days before, "end" after the last day (ends, UTC midnight, is still
// supported), "" earlier than that.
func supportStep(ends, now time.Time) string {
	from := func(days int) time.Time { return ends.UTC().AddDate(0, 0, days).Add(supportSwitchAt) }
	switch {
	case !now.Before(from(1)):
		return "end"
	case !now.Before(from(-14)):
		return "14"
	case !now.Before(from(-60)):
		return "60"
	}
	return ""
}

// supportItem returns the tag key of the notice that is due at now ("" for
// none) and its short text. ok=false means no statement: the version is
// unknown or the release list says nothing about it. Provider versions have a
// support period of their own and are never reported.
func supportItem(p pulse.Pulse, now time.Time) (key string, d pushproto.SupportDetails, ok bool) {
	c := p.ClusterInfo
	minor, ok := k8srelease.Minor(c.APIServer)
	if !ok {
		return "", d, false
	}
	if c.Managed {
		return "", d, true
	}
	if c.SupportEnds.IsZero() {
		return "", d, false
	}
	step := supportStep(c.SupportEnds, now)
	if step == "" {
		return "", d, true
	}
	return minor + "/" + step, pushproto.SupportDetails{Version: minor, Ends: c.SupportEnds.UTC().Format(time.DateOnly)}, true
}

// supportNotices builds the notice about the end of support (kind "support").
// The step is only in the tag, never in the level: the level goes to the relay,
// Apple and Google in plain text and would give the version away. now is the
// reporter clock, so a step begins without a change in the cluster. A seal
// error leaves the kind out (no statement), logged once, class only.
func supportNotices(log *slog.Logger, now func() time.Time) NoticeSource {
	const kind = "support"
	var once sync.Once
	build := func(p pulse.Pulse, keys pushproto.Keys, clusterID string) ([]pushproto.Notice, bool, error) {
		key, d, ok := supportItem(p, now())
		if !ok {
			return nil, false, nil
		}
		if key == "" {
			return []pushproto.Notice{}, true, nil // "none open", not null
		}
		blob, err := sealSupport(keys.Detail, clusterID, d)
		if err != nil {
			once.Do(func() {
				if log != nil {
					log.Warn("support notices left out of the report", slog.String("error_class", "seal"))
				}
			})
			return nil, false, nil
		}
		return []pushproto.Notice{{Tag: pushproto.NoticeTag(keys.Detail, kind, key), Level: "due", D: blob}}, true, nil
	}
	fingerprint := func(p pulse.Pulse, keys pushproto.Keys) (string, bool) {
		key, _, ok := supportItem(p, now())
		if !ok || key == "" {
			return "", ok
		}
		return pushproto.NoticeTag(keys.Detail, kind, key), true
	}
	return NoticeSource{Kind: kind, Build: build, Fingerprint: fingerprint}
}
