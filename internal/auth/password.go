// Package auth implements Servarr-style authentication modes (none, forms, external),
// Argon2id password hashing, Ent-backed SQLite sessions, per-IP login rate limiting, and API key checks.
package auth

import (
	"fmt"

	"github.com/alexedwards/argon2id"
)

const (
	minPasswordLen = 10
	maxPasswordLen = 256
)

var argonParams = &argon2id.Params{
	Memory:      64 * 1024, // 64 MiB
	Iterations:  3,
	Parallelism: 2,
	SaltLength:  16,
	KeyLength:   32,
}

// HashPassword hashes plaintext using Argon2id and returns a PHC-encoded hash string.
func HashPassword(plaintext string) (string, error) {
	if len(plaintext) < minPasswordLen {
		return "", fmt.Errorf("password must be at least %d characters", minPasswordLen)
	}
	if len(plaintext) > maxPasswordLen {
		return "", fmt.Errorf("password must be at most %d characters", maxPasswordLen)
	}

	return argon2id.CreateHash(plaintext, argonParams)
}

// VerifyPassword checks plaintext against a PHC-encoded Argon2id hash in constant time.
func VerifyPassword(plaintext, encoded string) (bool, error) {
	return argon2id.ComparePasswordAndHash(plaintext, encoded)
}
