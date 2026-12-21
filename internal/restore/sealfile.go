package restore

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/rvabraham/portal/internal/server"
)

const sealMagic = "PRTLSEAL\x01"

// InstanceHash returns a short stable hash for a server endpoint/socket path.
func InstanceHash(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(sum[:8])
}

// StateFilePath returns <state-dir>/servers/<hash>/state.seal.
func StateFilePath(stateDir, endpoint string) string {
	return filepath.Join(stateDir, "servers", InstanceHash(endpoint), "state.seal")
}

func loadOrCreateKey(stateDir string) ([]byte, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(stateDir, "seal.key")
	if raw, err := os.ReadFile(keyPath); err == nil && len(raw) == 32 {
		return raw, nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

// WriteSealed writes plaintext sealed with AES-256-GCM atomically (mode 0600).
func WriteSealed(stateDir, path string, plaintext []byte) error {
	key, err := loadOrCreateKey(stateDir)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	sealed := gcm.Seal(append([]byte(sealMagic), nonce...), nonce, plaintext, []byte(sealMagic))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadSealed decrypts a file created by WriteSealed.
func ReadSealed(stateDir, path string) ([]byte, error) {
	key, err := loadOrCreateKey(stateDir)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < len(sealMagic) || string(data[:len(sealMagic)]) != sealMagic {
		return nil, errors.New("invalid sealfile magic")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	rest := data[len(sealMagic):]
	if len(rest) < gcm.NonceSize() {
		return nil, errors.New("truncated sealfile nonce")
	}
	nonce := rest[:gcm.NonceSize()]
	ct := rest[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ct, []byte(sealMagic))
}

// SaveSnapshot seals and writes the server snapshot to disk.
func SaveSnapshot(stateDir, endpoint string, snap server.ServerSnapshot) error {
	if stateDir == "" {
		return nil
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return fmt.Errorf("marshal snapshot: %w", err)
	}
	return WriteSealed(stateDir, StateFilePath(stateDir, endpoint), raw)
}

// LoadSnapshot reads and unseals a saved server snapshot.
func LoadSnapshot(stateDir, endpoint string) (server.ServerSnapshot, bool, error) {
	if stateDir == "" {
		return server.ServerSnapshot{}, false, nil
	}
	p := StateFilePath(stateDir, endpoint)
	raw, err := ReadSealed(stateDir, p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return server.ServerSnapshot{}, false, nil
		}
		return server.ServerSnapshot{}, false, err
	}
	var snap server.ServerSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return server.ServerSnapshot{}, false, err
	}
	return snap, true, nil
}
