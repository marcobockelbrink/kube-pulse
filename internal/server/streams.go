package server

import (
	"errors"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// errEntryDeleted is the audit reason of a stream ended by EndDevice.
var errEntryDeleted = errors.New("revoked: entry deleted")

// DeviceStreams tracks the open streams of invited devices by device id, so
// that EndDevice can end them as soon as the device's entry is deleted.
// Each replica has its own (its own store, its own streams). Entries live
// only while a stream is open; ending a device leaves nothing behind.
type DeviceStreams struct {
	mu       sync.Mutex
	next     uint64
	byDevice map[string]map[uint64]func()
}

// NewDeviceStreams returns an empty registry.
func NewDeviceStreams() *DeviceStreams {
	return &DeviceStreams{byDevice: map[string]map[uint64]func(){}}
}

// add registers end for a stream of deviceID; remove unregisters it and is
// safe to call after end ran and more than once.
func (d *DeviceStreams) add(deviceID string, end func()) (remove func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.next++
	key := d.next
	if d.byDevice[deviceID] == nil {
		d.byDevice[deviceID] = map[uint64]func(){}
	}
	d.byDevice[deviceID][key] = end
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

// end ends and unregisters all streams of deviceID. The end functions run
// outside the lock; they only record the status and cancel.
func (d *DeviceStreams) end(deviceID string) {
	d.mu.Lock()
	m := d.byDevice[deviceID]
	delete(d.byDevice, deviceID)
	d.mu.Unlock()
	for _, end := range m {
		end()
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
// PermissionDenied "revoked" and drops its cached RBAC answer. It is wired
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
		s.Streams.end(deviceID)
	}
}

// revokedStatus is what a stream ended by EndDevice returns.
func revokedStatus() *status.Status { return status.New(codes.PermissionDenied, "revoked") }
