package credstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type fileStore struct {
	path string
}

// DefaultPath returns the per-user fallback credentials path. It is only used
// when the OS keychain is unavailable.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config directory: %w", err)
	}
	return filepath.Join(dir, "jitguard-cli", "credentials.json"), nil
}

// NewFileStore prepares the fallback credentials file location. The file is
// written with 0600 permissions (a user-only ACL on Windows) in a 0700
// directory.
func NewFileStore(path string) (Store, error) {
	if path == "" {
		return nil, errors.New("credentials file path is empty")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create credentials directory: %w", err)
	}
	if err := secureDir(dir); err != nil {
		return nil, fmt.Errorf("secure credentials directory: %w", err)
	}
	return &fileStore{path: path}, nil
}

func (s *fileStore) Save(ctx context.Context, credentials Credentials) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if err := validate(credentials); err != nil {
		return err
	}
	data, err := json.Marshal(credentials)
	if err != nil {
		return fmt.Errorf("encode credentials: %w", err)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create credentials directory: %w", err)
	}
	if err := secureDir(dir); err != nil {
		return fmt.Errorf("secure credentials directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".credentials-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary credentials file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil && !isWindows() {
		cleanup()
		return fmt.Errorf("set temporary credentials permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temporary credentials file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync temporary credentials file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close temporary credentials file: %w", err)
	}
	if err := secureFile(tmpName); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("secure temporary credentials file: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("replace credentials file: %w", err)
	}
	if err := secureFile(s.path); err != nil {
		return fmt.Errorf("secure credentials file: %w", err)
	}
	return nil
}

func (s *fileStore) Load(ctx context.Context) (Credentials, error) {
	if err := checkContext(ctx); err != nil {
		return Credentials{}, err
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Credentials{}, ErrNotFound
		}
		return Credentials{}, fmt.Errorf("read credentials file: %w", err)
	}
	var credentials Credentials
	if err := json.Unmarshal(data, &credentials); err != nil {
		return Credentials{}, fmt.Errorf("decode stored credentials: %w", err)
	}
	if err := validate(credentials); err != nil {
		return Credentials{}, err
	}
	return credentials, nil
}

func (s *fileStore) Delete(ctx context.Context) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete credentials file: %w", err)
	}
	return nil
}
