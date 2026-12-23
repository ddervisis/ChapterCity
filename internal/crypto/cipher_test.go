package crypto_test

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	ccrypto "github.com/ddervisis/ChapterCity/internal/crypto"
)

func TestCipherEncryptDecryptRoundTrip(t *testing.T) {
	t.Parallel()

	key := bytes.Repeat([]byte{0x42}, ccrypto.KeySize)
	c, err := ccrypto.NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher() error = %v", err)
	}

	inputs := []string{"", "super-secret-api-key", "日本語パスワード🔐"}
	for _, plaintext := range inputs {
		enc1, err := c.Encrypt(plaintext)
		if err != nil {
			t.Fatalf("Encrypt(%q) error = %v", plaintext, err)
		}
		enc2, err := c.Encrypt(plaintext)
		if err != nil {
			t.Fatalf("second Encrypt(%q) error = %v", plaintext, err)
		}
		if enc1 == enc2 {
			t.Fatalf("Encrypt produced identical ciphertexts for same plaintext (nonce reuse)")
		}

		got, err := c.Decrypt(enc1)
		if err != nil {
			t.Fatalf("Decrypt() error = %v", err)
		}
		if got != plaintext {
			t.Fatalf("Decrypt() = %q, want %q", got, plaintext)
		}
	}
}

func TestCipherDetectsTamperingAndWrongKey(t *testing.T) {
	t.Parallel()

	c1, err := ccrypto.NewCipher(bytes.Repeat([]byte{0x11}, ccrypto.KeySize))
	if err != nil {
		t.Fatalf("NewCipher(1) error = %v", err)
	}
	c2, err := ccrypto.NewCipher(bytes.Repeat([]byte{0x22}, ccrypto.KeySize))
	if err != nil {
		t.Fatalf("NewCipher(2) error = %v", err)
	}

	enc, err := c1.Encrypt("qbittorrent-password")
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}

	if _, err := c2.Decrypt(enc); !errors.Is(err, ccrypto.ErrInvalidCiphertext) {
		t.Fatalf("wrong-key Decrypt() err = %v, want ErrInvalidCiphertext", err)
	}

	tampered := enc[:len(enc)-2] + "AA"
	if tampered == enc {
		tampered = enc[:len(enc)-2] + "BB"
	}
	if _, err := c1.Decrypt(tampered); !errors.Is(err, ccrypto.ErrInvalidCiphertext) {
		t.Fatalf("tampered Decrypt() err = %v, want ErrInvalidCiphertext", err)
	}

	if _, err := c1.Decrypt("not-prefixed"); !errors.Is(err, ccrypto.ErrInvalidCiphertext) {
		t.Fatalf("unprefixed Decrypt() err = %v, want ErrInvalidCiphertext", err)
	}
}

func TestLoadOrGenerateKeyFileAndEnv(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	key1, err := ccrypto.LoadOrGenerateKey(dir, "")
	if err != nil {
		t.Fatalf("LoadOrGenerateKey() error = %v", err)
	}
	if len(key1) != ccrypto.KeySize {
		t.Fatalf("len(key1) = %d, want %d", len(key1), ccrypto.KeySize)
	}

	info, err := os.Stat(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("stat master.key: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("master.key mode = %o, want 0600", perm)
	}

	// Reload from disk returns the same key.
	key2, err := ccrypto.LoadOrGenerateKey(dir, "")
	if err != nil {
		t.Fatalf("reload LoadOrGenerateKey() error = %v", err)
	}
	if !bytes.Equal(key1, key2) {
		t.Fatal("reloaded master.key did not match generated key")
	}

	// Env key (hex and base64) takes precedence over disk key.
	override := bytes.Repeat([]byte{0xAB}, ccrypto.KeySize)
	fromHex, err := ccrypto.LoadOrGenerateKey(dir, hex.EncodeToString(override))
	if err != nil {
		t.Fatalf("hex env LoadOrGenerateKey() error = %v", err)
	}
	if !bytes.Equal(fromHex, override) {
		t.Fatal("hex env key did not override disk key")
	}

	fromB64, err := ccrypto.LoadOrGenerateKey(dir, base64.StdEncoding.EncodeToString(override))
	if err != nil {
		t.Fatalf("base64 env LoadOrGenerateKey() error = %v", err)
	}
	if !bytes.Equal(fromB64, override) {
		t.Fatal("base64 env key did not override disk key")
	}
}
