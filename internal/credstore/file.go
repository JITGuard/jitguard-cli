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

// DefaultPath returns the per-user fallback credentials file path.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config directory: %w", err)
	}
	return filepath.Join(dir, "jitguard-cli", "credentials.json"), nil
}

// NewFileStore prepares the user-only fallback credentials file location.
func NewFileStore(path string) (Store, error) {
	if path == "" {
		return nil, errors.New("credentials file path is empty")
	}
	if err := EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("prepare credentials directory: %w", err)
	}
	return &fileStore{path: path}, nil
}

// EnsurePrivateDir creates dir with user-only permissions and tightens an existing directory.
func EnsurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return secureDir(dir)
}

// WritePrivateFile atomically replaces path with data using a user-only temporary file.
func WritePrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil && !isWindows() {
		cleanup()
		return fmt.Errorf("set temporary file permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync temporary file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close temporary file: %w", err)
	}
	if err := secureFile(tmpName); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("secure temporary file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("replace file: %w", err)
	}
	if err := secureFile(path); err != nil {
		return fmt.Errorf("secure file: %w", err)
	}
	return nil
}

func (s *fileStore) read() (map[string]Credentials, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]Credentials{}, nil
		}
		return nil, fmt.Errorf("read credentials file: %w", err)
	}
	var stored map[string]Credentials
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("decode stored credentials: %w", err)
	}
	if stored == nil {
		stored = map[string]Credentials{}
	}
	return stored, nil
}

func (s *fileStore) write(stored map[string]Credentials) error {
	data, err := json.Marshal(stored)
	if err != nil {
		return fmt.Errorf("encode credentials: %w", err)
	}
	if err := WritePrivateFile(s.path, data); err != nil {
		return fmt.Errorf("write credentials file: %w", err)
	}
	return nil
}

func (s *fileStore) Save(ctx context.Context, credentials Credentials) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if err := validate(credentials); err != nil {
		return err
	}
	stored, err := s.read()
	if err != nil {
		return err
	}
	stored[credentials.Endpoint] = credentials
	return s.write(stored)
}

func (s *fileStore) Load(ctx context.Context, endpoint string) (Credentials, error) {
	if err := checkContext(ctx); err != nil {
		return Credentials{}, err
	}
	stored, err := s.read()
	if err != nil {
		return Credentials{}, err
	}
	credentials, ok := stored[endpoint]
	if !ok {
		return Credentials{}, ErrNotFound
	}
	if err := validate(credentials); err != nil {
		return Credentials{}, err
	}
	if credentials.Endpoint != endpoint {
		return Credentials{}, ErrNotFound
	}
	return credentials, nil
}

func (s *fileStore) Delete(ctx context.Context, endpoint string) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	stored, err := s.read()
	if err != nil {
		return err
	}
	if _, ok := stored[endpoint]; !ok {
		return nil
	}
	delete(stored, endpoint)
	if len(stored) == 0 {
		if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("delete credentials file: %w", err)
		}
		return nil
	}
	return s.write(stored)
}
