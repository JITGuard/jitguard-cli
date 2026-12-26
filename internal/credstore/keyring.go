package credstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zalando/go-keyring"
)

const (
	// ServiceName is the keyring service under which CLI credentials live.
	ServiceName = "jitguard-cli"
	// AccountName is the keyring account entry holding the current session.
	AccountName = "credentials"
)

// Keyring is the subset of the OS keychain operations the CLI needs. It
// matches *github.com/zalando/go-keyring and is a seam for tests.
type Keyring interface {
	Set(service, user, secret string) error
	Get(service, user string) (string, error)
	Delete(service, user string) error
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
	account string
}

// NewKeyringStore stores credentials as a JSON secret in the OS keychain.
func NewKeyringStore(ring Keyring, service, account string) Store {
	return &keyringStore{ring: ring, service: service, account: account}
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
	if err := s.ring.Set(s.service, s.account, string(secret)); err != nil {
		return fmt.Errorf("save credentials to OS keychain: %w", err)
	}
	return nil
}

func (s *keyringStore) Load(ctx context.Context) (Credentials, error) {
	if err := checkContext(ctx); err != nil {
		return Credentials{}, err
	}
	secret, err := s.ring.Get(s.service, s.account)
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
	return credentials, nil
}

func (s *keyringStore) Delete(ctx context.Context) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if err := s.ring.Delete(s.service, s.account); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("delete credentials from OS keychain: %w", err)
	}
	return nil
}

// Open selects the OS keychain when it is usable and otherwise falls back to a
// user-only credentials file, calling warn once with a visible explanation.
func Open(warn func(message string)) (Store, error) {
	path, err := DefaultPath()
	if err != nil {
		return nil, err
	}
	return OpenWith(warn, keyringBackend{}, path)
}

// OpenWith is Open with the keyring and fallback path injected for tests.
func OpenWith(warn func(message string), ring Keyring, path string) (Store, error) {
	keychain := NewKeyringStore(ring, ServiceName, AccountName)

	// Probe without writing: a missing entry still proves the keychain is
	// reachable. Any other error means headless/unavailable and triggers the
	// file fallback.
	_, err := ring.Get(ServiceName, AccountName)
	if err == nil || errors.Is(err, keyring.ErrNotFound) {
		return keychain, nil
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
