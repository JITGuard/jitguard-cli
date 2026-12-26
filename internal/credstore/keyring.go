package credstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zalando/go-keyring"
)

const (
	// ServiceName is the keyring service under which CLI credentials live.
	ServiceName  = "jitguard-cli"
	probeAccount = "credentials"
)

// Keyring is the subset of OS keychain operations the CLI needs.
type Keyring interface {
	Set(service, user, secret string) error
	Get(service, user string) (string, error)
	Delete(service, user string) error
}

// keyringCoordinate identifies one entry in the OS keychain.
type keyringCoordinate struct {
	service string
	account string
}

func (c keyringCoordinate) get(ring Keyring) (string, error) {
	return ring.Get(c.service, c.account)
}

func (c keyringCoordinate) set(ring Keyring, secret string) error {
	return ring.Set(c.service, c.account, secret)
}

func (c keyringCoordinate) delete(ring Keyring) error {
	return ring.Delete(c.service, c.account)
}

// keyringBackend adapts the package-level zalando/go-keyring functions.
type keyringBackend struct{}

func (keyringBackend) Set(service, user, secret string) error {
	return keyring.Set(service, user, secret)
}

func (keyringBackend) Get(service, user string) (string, error) {
	return keyring.Get(service, user)
}

func (keyringBackend) Delete(service, user string) error {
	return keyring.Delete(service, user)
}

type keyringStore struct {
	ring    Keyring
	service string
}

// NewKeyringStore stores endpoint-scoped credentials as JSON in the OS keychain.
func NewKeyringStore(ring Keyring, service string) Store {
	return &keyringStore{ring: ring, service: service}
}

func (s *keyringStore) coordinate(endpoint string) keyringCoordinate {
	sum := sha256.Sum256([]byte(endpoint))
	return keyringCoordinate{service: s.service, account: "credentials-" + hex.EncodeToString(sum[:])}
}

func (s *keyringStore) Save(ctx context.Context, credentials Credentials) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if err := validate(credentials); err != nil {
		return err
	}
	secret, err := json.Marshal(credentials)
	if err != nil {
		return fmt.Errorf("encode credentials: %w", err)
	}
	if err := s.coordinate(credentials.Endpoint).set(s.ring, string(secret)); err != nil {
		return fmt.Errorf("save credentials to OS keychain: %w", err)
	}
	return nil
}

func (s *keyringStore) Load(ctx context.Context, endpoint string) (Credentials, error) {
	if err := checkContext(ctx); err != nil {
		return Credentials{}, err
	}
	secret, err := s.coordinate(endpoint).get(s.ring)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return Credentials{}, ErrNotFound
		}
		return Credentials{}, fmt.Errorf("read credentials from OS keychain: %w", err)
	}
	var credentials Credentials
	if err := json.Unmarshal([]byte(secret), &credentials); err != nil {
		return Credentials{}, fmt.Errorf("decode stored credentials: %w", err)
	}
	if err := validate(credentials); err != nil {
		return Credentials{}, err
	}
	if credentials.Endpoint != endpoint {
		return Credentials{}, ErrNotFound
	}
	return credentials, nil
}

func (s *keyringStore) Delete(ctx context.Context, endpoint string) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if err := s.coordinate(endpoint).delete(s.ring); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("delete credentials from OS keychain: %w", err)
	}
	return nil
}

// Open selects the OS keychain when usable, otherwise a user-only file fallback.
func Open(warn func(message string)) (Store, error) {
	return open(warn, keyringBackend{}, DefaultPath)
}

// OpenWith is Open with the keyring and fallback path injected for tests.
func OpenWith(warn func(message string), ring Keyring, path string) (Store, error) {
	return open(warn, ring, func() (string, error) { return path, nil })
}

func open(warn func(message string), ring Keyring, fallbackPath func() (string, error)) (Store, error) {
	probe := keyringCoordinate{service: ServiceName, account: probeAccount}
	_, err := probe.get(ring)
	if err == nil || errors.Is(err, keyring.ErrNotFound) {
		return NewKeyringStore(ring, ServiceName), nil
	}
	path, pathErr := fallbackPath()
	if pathErr != nil {
		return nil, fmt.Errorf("OS keychain unavailable (%v) and fallback credentials path could not be resolved: %w", err, pathErr)
	}
	file, fileErr := NewFileStore(path)
	if fileErr != nil {
		return nil, fmt.Errorf("OS keychain unavailable (%v) and fallback credentials file could not be prepared: %w", err, fileErr)
	}
	if warn != nil {
		warn(fmt.Sprintf(
			"OS keychain is unavailable (%v); storing CLI credentials in %s with user-only permissions. Protect this file like a password.",
			err, path,
		))
	}
	return file, nil
}
