package cli

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/oauth2"
)

// Session is the stored login (issuer, client and tokens).
type Session struct {
	Issuer   string        `json:"issuer"`
	ClientID string        `json:"client_id"`
	Token    *oauth2.Token `json:"token"`
}

// Store keeps session and device credentials in Dir (0700, files 0600).
// This is a developer tool: on phones the device key lives in the Secure
// Enclave / Android Keystore instead of a file.
type Store struct{ Dir string }

// DefaultStore uses ~/.config/kubepulse.
func DefaultStore() (*Store, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return &Store{Dir: filepath.Join(dir, "kubepulse")}, nil
}

func (s *Store) write(name string, data []byte) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(s.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, "."+name+".*.tmp") // unique: parallel CLI runs do not collide
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.Dir, name))
}

// SaveSession stores the login.
func (s *Store) SaveSession(sess Session) error {
	b, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	return s.write("session.json", b)
}

// LoadSession reads the login.
func (s *Store) LoadSession() (Session, error) {
	var sess Session
	b, err := os.ReadFile(filepath.Join(s.Dir, "session.json"))
	if err != nil {
		return sess, err
	}
	if err := json.Unmarshal(b, &sess); err != nil || sess.Token == nil {
		return sess, fmt.Errorf("invalid session file")
	}
	return sess, nil
}

// SaveDevice stores the device key and certificate chain (PEM). The
// combined file device.pem (chain + key) is written atomically first and is
// what LoadDevice uses, so a key never ends up next to a foreign chain.
func (s *Store) SaveDevice(keyPEM, chainPEM []byte) error {
	if err := s.write("device.pem", append(append([]byte{}, chainPEM...), keyPEM...)); err != nil {
		return err
	}
	// separate files for tools that expect them
	if err := s.write("device-chain.pem", chainPEM); err != nil {
		return err
	}
	return s.write("device.key", keyPEM)
}

// LoadDevice returns the device certificate for mTLS.
func (s *Store) LoadDevice() (tls.Certificate, error) {
	combined := filepath.Join(s.Dir, "device.pem")
	return tls.LoadX509KeyPair(combined, combined)
}
