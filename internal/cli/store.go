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
	tmp := filepath.Join(s.Dir, "."+name+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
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

// SaveDevice stores the device key and certificate chain (PEM).
func (s *Store) SaveDevice(keyPEM, chainPEM []byte) error {
	if err := s.write("device.key", keyPEM); err != nil {
		return err
	}
	return s.write("device-chain.pem", chainPEM)
}

// LoadDevice returns the device certificate for mTLS.
func (s *Store) LoadDevice() (tls.Certificate, error) {
	return tls.LoadX509KeyPair(filepath.Join(s.Dir, "device-chain.pem"), filepath.Join(s.Dir, "device.key"))
}
