// Package crypto provides AES-256-GCM at-rest encryption for third-party credentials stored in SQLite.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// KeySize is the required AES-256 key length in bytes.
	KeySize       = 32
	cipherPrefix  = "v1:"
	keyFileMode   = 0o600
	configDirMode = 0o700
)

var (
	// ErrInvalidKey indicates a master key is malformed or not 32 bytes.
	ErrInvalidKey = errors.New("invalid master key")
	// ErrInvalidCiphertext indicates a ciphertext envelope is corrupt or failed authentication.
	ErrInvalidCiphertext = errors.New("invalid ciphertext")
)

// Cipher encrypts and decrypts string secrets using AES-256-GCM.
type Cipher struct {
	aead cipher.AEAD
}

// NewCipher creates an AES-256-GCM Cipher from a 32-byte key.
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("%w: got %d bytes, want %d", ErrInvalidKey, len(key), KeySize)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create aes cipher: %w", err)
	}

	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create gcm aead: %w", err)
	}

	return &Cipher{aead: aead}, nil
}

// LoadOrGenerateKey loads the 32-byte master key from envKey (hex or base64),
// falling back to <configDir>/master.key and auto-generating it with 0600 perms if absent.
func LoadOrGenerateKey(configDir, envKey string) ([]byte, error) {
	if trimmed := strings.TrimSpace(envKey); trimmed != "" {
		return ParseKey(trimmed)
	}

	if err := os.MkdirAll(configDir, configDirMode); err != nil {
		return nil, fmt.Errorf("create config directory %q: %w", configDir, err)
	}

	keyPath := filepath.Join(configDir, "master.key")
	raw, err := os.ReadFile(keyPath) //nolint:gosec // keyPath is derived from trusted CONFIG_DIR.
	if err == nil {
		return ParseKey(string(raw))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read master key %q: %w", keyPath, err)
	}

	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate master key: %w", err)
	}

	encoded := hex.EncodeToString(key) + "\n"
	if err := writeKeyAtomic(keyPath, []byte(encoded)); err != nil {
		return nil, err
	}

	return key, nil
}

// ParseKey decodes a 32-byte key encoded as 64-character hex or base64.
func ParseKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty key", ErrInvalidKey)
	}

	if len(trimmed) == KeySize*2 {
		if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) == KeySize {
			return decoded, nil
		}
	}

	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(trimmed); err == nil && len(decoded) == KeySize {
			return decoded, nil
		}
	}

	return nil, fmt.Errorf("%w: must decode to %d bytes as hex or base64", ErrInvalidKey, KeySize)
}

// Encrypt encrypts plaintext with a fresh random nonce and returns a versioned string.
func (c *Cipher) Encrypt(plaintext string) (string, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}

	sealed := c.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return cipherPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt authenticates and decrypts a versioned ciphertext produced by Encrypt.
func (c *Cipher) Decrypt(encoded string) (string, error) {
	if !strings.HasPrefix(encoded, cipherPrefix) {
		return "", fmt.Errorf("%w: missing version prefix", ErrInvalidCiphertext)
	}

	payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, cipherPrefix))
	if err != nil {
		return "", fmt.Errorf("%w: decode base64: %w", ErrInvalidCiphertext, err)
	}

	nonceSize := c.aead.NonceSize()
	if len(payload) < nonceSize {
		return "", fmt.Errorf("%w: payload shorter than nonce", ErrInvalidCiphertext)
	}

	nonce, ciphertext := payload[:nonceSize], payload[nonceSize:]
	plaintext, err := c.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("%w: authentication failed", ErrInvalidCiphertext)
	}

	return string(plaintext), nil
}

func writeKeyAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".master-key-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp key file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(keyFileMode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp key file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp key file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp key file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp key file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename key file: %w", err)
	}
	tmpPath = ""

	return nil
}
