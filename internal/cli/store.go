package cli

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/oauth2"
)

// Session is the stored login (issuer, client and tokens).
type Session struct {
	Issuer   string        `json:"issuer"`
	ClientID string        `json:"client_id"`
	Token    *oauth2.Token `json:"token"`
	Unbound  bool          `json:"unbound,omitempty"`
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
	tmp, err := s.writeTemp(name, data)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }()
	return os.Rename(tmp, filepath.Join(s.Dir, name))
}

// writeTemp writes data to a new 0600 temp file in Dir (0700) and returns
// its path; the caller removes it.
func (s *Store) writeTemp(name string, data []byte) (string, error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(s.Dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(s.Dir, "."+name+".*.tmp") // unique: parallel CLI runs do not collide
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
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

// Key returns the device key (EC P-256, device.key, 0600), creating it on
// first use. It is independent of the certificate chain: logins bind their
// tokens to it (DPoP) and enrollments certify it, so it stays the same across
// logins, refreshes and renewals. Creation is atomic and never replaces an
// existing key, so parallel CLI runs agree on one key.
func (s *Store) Key() (*ecdsa.PrivateKey, error) {
	path := filepath.Join(s.Dir, "device.key")
	if fi, err := os.Stat(path); err == nil {
		return readKey(path, fi)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	tmp, err := s.writeTemp("device.key", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(tmp) }()
	if err := os.Link(tmp, path); err != nil {
		if errors.Is(err, fs.ErrExist) { // another run was faster: use its key
			fi, serr := os.Stat(path)
			if serr != nil {
				return nil, serr
			}
			return readKey(path, fi)
		}
		return nil, err
	}
	return key, nil
}

// readKey refuses a key file that group or others may access.
func readKey(path string, fi fs.FileInfo) (*ecdsa.PrivateKey, error) {
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("%s is accessible by group/others (mode %04o): refusing to use it, chmod it to 0600", path, perm)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseKey(b)
}

func parseKey(b []byte) (*ecdsa.PrivateKey, error) {
	blk, _ := pem.Decode(b)
	if blk == nil || blk.Type != "EC PRIVATE KEY" {
		return nil, errors.New("device.key: no EC private key")
	}
	key, err := x509.ParseECPrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("device.key: %w", err)
	}
	if key.Curve != elliptic.P256() {
		return nil, errors.New("device.key: not EC P-256")
	}
	return key, nil
}

// SaveDevice stores the certificate chain (PEM) issued for key, the key that
// signed the CSR. The chain's leaf must certify key, so a chain is never
// paired with another key. The combined file device.pem (chain + key) is
// written atomically and is what LoadDevice uses.
func (s *Store) SaveDevice(key *ecdsa.PrivateKey, chainPEM []byte) error {
	if key == nil {
		return errors.New("no device key")
	}
	blk, _ := pem.Decode(chainPEM)
	if blk == nil || blk.Type != "CERTIFICATE" {
		return errors.New("certificate chain: no certificate")
	}
	leaf, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return fmt.Errorf("certificate chain: %w", err)
	}
	if pub, ok := leaf.PublicKey.(*ecdsa.PublicKey); !ok || !pub.Equal(&key.PublicKey) {
		return errors.New("certificate chain was not issued for the device key")
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	if err := s.write("device.pem", append(append([]byte{}, chainPEM...), keyPEM...)); err != nil {
		return err
	}
	// separate chain file for tools that expect it (device.key is the key)
	return s.write("device-chain.pem", chainPEM)
}

// LoadDevice returns the device certificate for mTLS.
func (s *Store) LoadDevice() (tls.Certificate, error) {
	combined := filepath.Join(s.Dir, "device.pem")
	return tls.LoadX509KeyPair(combined, combined)
}
