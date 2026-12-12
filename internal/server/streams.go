package server

import (
	"crypto/x509"
	"errors"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

// Audit reasons of streams ended through the store's fast path.
var (
	// errEntryDeleted: the device's entry was deleted (EndDevice).
	errEntryDeleted = errors.New("revoked: entry deleted")
	// errCertSuperseded: the entry no longer names the stream's certificate
	// (a renewed one became current, or the entry turned unusable).
	errCertSuperseded = errors.New("revoked: certificate no longer current")
	// errSerialRevoked: a Revocation names the stream's certificate serial.
	errSerialRevoked = errors.New("revoked: certificate serial revoked")
)

// DeviceStreams tracks open streams so that the stores' callbacks can end
// them at once. Invited devices' streams are found by device id and the
// fingerprint of the certificate each was opened with: all of a device when
// its entry is deleted (EndDevice), or only those whose certificate is no
// longer the entry's current one (EndStaleStreams; a renewal keeps the
// device id, so the stream of the new certificate must survive). Every
// stream, OIDC or invited, is also found by its certificate serial, for a
// Revocation (EndSerial). Each replica has its own (its own stores, its own
// streams). Entries live only while a stream is open; ending leaves nothing
// behind. The few callbacks scan all open streams (bounded by the
// connection limits); that keeps one table instead of two indexes.
type DeviceStreams struct {
	mu      sync.Mutex
	next    uint64
	streams map[uint64]stream
}

type stream struct {
	device string // invited device id; "" for OIDC devices
	cert   string // hex SHA-256 of the certificate the stream was opened with
	serial string // serial of that certificate, lowercase hex
	end    func(reason error)
}

// NewDeviceStreams returns an empty registry.
func NewDeviceStreams() *DeviceStreams {
	return &DeviceStreams{streams: map[uint64]stream{}}
}

// add registers end for a stream opened with the certificate certSHA256 and
// serial, of the invited device deviceID ("" for an OIDC device); remove
// unregisters it and is safe to call after end ran and more than once.
func (d *DeviceStreams) add(deviceID, certSHA256, serial string, end func(reason error)) (remove func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.next++
	key := d.next
	d.streams[key] = stream{device: deviceID, cert: certSHA256, serial: serial, end: end}
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.streams, key)
	}
}

// end ends and unregisters all streams of deviceID.
func (d *DeviceStreams) end(deviceID string, reason error) { d.endUnless(deviceID, "", reason) }

// endUnless ends and unregisters the streams of deviceID whose certificate
// is not keep; keep == "" ends all. deviceID "" matches nothing (OIDC
// streams have no device id).
func (d *DeviceStreams) endUnless(deviceID, keep string, reason error) {
	if deviceID == "" {
		return
	}
	d.endWhere(func(s stream) bool { return s.device == deviceID && (keep == "" || s.cert != keep) }, reason)
}

// endSerial ends and unregisters all streams opened with a certificate of
// this serial ("" matches nothing).
func (d *DeviceStreams) endSerial(serial string, reason error) {
	if serial == "" {
		return
	}
	d.endWhere(func(s stream) bool { return s.serial == serial }, reason)
}

// endWhere ends and unregisters the matching streams. The end functions run
// outside the lock; they only record the status and cancel.
func (d *DeviceStreams) endWhere(match func(stream) bool, reason error) {
	d.mu.Lock()
	var ends []func(error)
	for k, s := range d.streams {
		if match(s) {
			ends = append(ends, s.end)
			delete(d.streams, k)
		}
	}
	d.mu.Unlock()
	for _, end := range ends {
		end(reason)
	}
}

// count is the number of registered streams (tests).
func (d *DeviceStreams) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.streams)
}

// devices is the number of invited device ids with registered streams (tests).
func (d *DeviceStreams) devices() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	seen := map[string]bool{}
	for _, s := range d.streams {
		if s.device != "" {
			seen[s.device] = true
		}
	}
	return len(seen)
}

// EndDevice ends all open streams of an invited device at once with
// PermissionDenied "revoked" and drops its cached RBAC answers. It is wired
// to the invitation store's OnDelete, which is only a fast path: every call
// and every stream recheck still looks the entry up. It never blocks on
// the streams.
func (s Security) EndDevice(deviceID string) {
	if deviceID == "" {
		return
	}
	if s.Auth != nil {
		s.Auth.ForgetDevice(deviceID)
	}
	if s.Streams != nil {
		s.Streams.end(deviceID, errEntryDeleted)
	}
}

// EndStaleStreams ends the open streams of an invited device that were
// opened with another certificate than currentCertSHA256 ("" = all) with
// PermissionDenied "revoked", and drops the device's cached RBAC answers.
// It is wired to the invitation store's OnCertChange (a renewed certificate
// was promoted, or the entry turned unusable); like EndDevice it is only a
// fast path and never blocks on the streams.
func (s Security) EndStaleStreams(deviceID, currentCertSHA256 string) {
	if deviceID == "" {
		return
	}
	if s.Auth != nil {
		s.Auth.ForgetDevice(deviceID)
	}
	if s.Streams != nil {
		s.Streams.endUnless(deviceID, currentCertSHA256, errCertSuperseded)
	}
}

// EndSerial ends all open streams, OIDC or invited, whose certificate has
// this serial (any form NormalizeSerial accepts) with PermissionDenied
// "revoked". It is wired to the revocation store's OnRevoke; like EndDevice
// it is only a fast path (every call and every stream recheck checks the
// serial) and never blocks on the streams.
func (s Security) EndSerial(serial string) {
	norm, ok := invite.NormalizeSerial(serial)
	if !ok || s.Streams == nil {
		return
	}
	s.Streams.endSerial(norm, errSerialRevoked)
}

// certSerial is the serial of cert as the revocation store compares it.
func certSerial(cert *x509.Certificate) string { return cert.SerialNumber.Text(16) }

// revokedStatus is what a stream ended through the store returns.
func revokedStatus() *status.Status { return status.New(codes.PermissionDenied, "revoked") }
