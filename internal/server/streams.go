package server

import (
	"errors"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Audit reasons of streams ended through the store's fast path.
var (
	// errEntryDeleted: the device's entry was deleted (EndDevice).
	errEntryDeleted = errors.New("revoked: entry deleted")
	// errCertSuperseded: the entry no longer names the stream's certificate
	// (a renewed one became current, or the entry turned unusable).
	errCertSuperseded = errors.New("revoked: certificate no longer current")
)

// DeviceStreams tracks the open streams of invited devices by device id and
// the fingerprint of the certificate each was opened with, so that the
// store's callbacks can end them at once: all of a device when its entry is
// deleted (EndDevice), or only those whose certificate is no longer the
// entry's current one (EndStaleStreams; a renewal keeps the device id, so
// the stream of the new certificate must survive). Each replica has its own
// (its own store, its own streams). Entries live only while a stream is
// open; ending leaves nothing behind.
type DeviceStreams struct {
	mu       sync.Mutex
	next     uint64
	byDevice map[string]map[uint64]stream
}

type stream struct {
	cert string // hex SHA-256 of the certificate the stream was opened with
	end  func(reason error)
}

// NewDeviceStreams returns an empty registry.
func NewDeviceStreams() *DeviceStreams {
	return &DeviceStreams{byDevice: map[string]map[uint64]stream{}}
}

// add registers end for a stream of deviceID opened with the certificate
// certSHA256; remove unregisters it and is safe to call after end ran and
// more than once.
func (d *DeviceStreams) add(deviceID, certSHA256 string, end func(reason error)) (remove func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.next++
	key := d.next
	if d.byDevice[deviceID] == nil {
		d.byDevice[deviceID] = map[uint64]stream{}
	}
	d.byDevice[deviceID][key] = stream{cert: certSHA256, end: end}
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if m := d.byDevice[deviceID]; m != nil {
			delete(m, key)
			if len(m) == 0 {
				delete(d.byDevice, deviceID)
			}
		}
	}
}

// end ends and unregisters all streams of deviceID.
func (d *DeviceStreams) end(deviceID string, reason error) { d.endUnless(deviceID, "", reason) }

// endUnless ends and unregisters the streams of deviceID whose certificate
// is not keep; keep == "" ends all. The end functions run outside the lock;
// they only record the status and cancel.
func (d *DeviceStreams) endUnless(deviceID, keep string, reason error) {
	d.mu.Lock()
	var ends []func(error)
	for k, s := range d.byDevice[deviceID] {
		if keep == "" || s.cert != keep {
			ends = append(ends, s.end)
			delete(d.byDevice[deviceID], k)
		}
	}
	if len(d.byDevice[deviceID]) == 0 {
		delete(d.byDevice, deviceID)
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
	n := 0
	for _, m := range d.byDevice {
		n += len(m)
	}
	return n
}

// devices is the number of device ids with registered streams (tests).
func (d *DeviceStreams) devices() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.byDevice)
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

// revokedStatus is what a stream ended through the store returns.
func revokedStatus() *status.Status { return status.New(codes.PermissionDenied, "revoked") }
