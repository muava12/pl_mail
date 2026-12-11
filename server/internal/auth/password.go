// Package auth holds the browser session: password login, first-run setup and
// the app passwords Settings mints for JMAP clients.
//
// The schema is frozen, so this package adds no table. It writes the user, the
// account and the api_token rows the PHP reference writes, in formats that
// reference can read back (ApiToken.php, Symfony's password hasher): an argon2id
// PHC string for a password, a SHA-256 hex digest for an app password.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

// Password hashing parameters, libsodium's moderate limits: the same shape of
// hash Symfony's sodium hasher writes, so the PHP reference can verify one this
// server wrote.
const (
	argonTime    uint32 = 3
	argonMemory  uint32 = 64 * 1024 // KiB
	argonThreads uint8  = 1
	argonKeyLen  uint32 = 32
	argonSaltLen        = 16
)

// MinPasswordLen is the floor the setup and login forms enforce.
const MinPasswordLen = 8

// ErrWrongPassword means the hash did not answer to the password. Never wrap it
// with detail: a caller that logs the error would log a credential.
var ErrWrongPassword = errors.New("wrong password")

// HashPassword returns an argon2id PHC string, the format PHP's password_verify
// reads.
func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("read salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword answers whether password matches the stored hash. It accepts
// every format the PHP reference can have written: argon2id and argon2i from its
// sodium hasher, and bcrypt (with or without the $2y$ marks PHP writes) from a
// stack without sodium.
func VerifyPassword(hash, password string) error {
	switch {
	case strings.HasPrefix(hash, "$argon2id$"), strings.HasPrefix(hash, "$argon2i$"):
		salt, key, memory, time, threads, err := parseArgonHash(hash)
		if err != nil {
			return err
		}
		var computed []byte
		if strings.HasPrefix(hash, "$argon2i$") {
			computed = argon2.Key([]byte(password), salt, time, memory, threads, uint32(len(key)))
		} else {
			computed = argon2.IDKey([]byte(password), salt, time, memory, threads, uint32(len(key)))
		}
		if subtle.ConstantTimeCompare(computed, key) != 1 {
			return ErrWrongPassword
		}
		return nil
	case strings.HasPrefix(hash, "$2a$"), strings.HasPrefix(hash, "$2b$"), strings.HasPrefix(hash, "$2y$"):
		// Go's bcrypt refuses the $2y$ prefix PHP writes. The two differ in the
		// prefix alone, so one comparison answers both.
		normalised := hash
		if strings.HasPrefix(hash, "$2y$") {
			normalised = "$2a$" + hash[len("$2y$"):]
		}
		if err := bcrypt.CompareHashAndPassword([]byte(normalised), []byte(password)); err != nil {
			return ErrWrongPassword
		}
		return nil
	}
	return fmt.Errorf("unsupported password hash %.7s…", hash)
}

// parseArgonHash reads $argon2id$v=19$m=…,t=…,p=…$salt$key.
func parseArgonHash(hash string) (salt, key []byte, memory, time uint32, threads uint8, err error) {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 {
		return nil, nil, 0, 0, 0, fmt.Errorf("malformed argon2 hash: %d fields", len(parts))
	}
	var version int
	if _, err = fmt.Sscanf(parts[2], "v=%d", &version); err != nil {
		return nil, nil, 0, 0, 0, fmt.Errorf("argon2 version: %w", err)
	}
	if version != argon2.Version {
		return nil, nil, 0, 0, 0, fmt.Errorf("argon2 version %d, this build writes %d", version, argon2.Version)
	}
	if _, err = fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &time, &threads); err != nil {
		return nil, nil, 0, 0, 0, fmt.Errorf("argon2 parameters: %w", err)
	}
	if salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil {
		return nil, nil, 0, 0, 0, fmt.Errorf("argon2 salt: %w", err)
	}
	if key, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil {
		return nil, nil, 0, 0, 0, fmt.Errorf("argon2 key: %w", err)
	}
	if len(key) < 16 {
		return nil, nil, 0, 0, 0, errors.New("argon2 key is too short")
	}
	return salt, key, memory, time, threads, nil
}

// HashAppPassword is the digest the frozen api_token.token_hash column holds: a
// plain SHA-256 hex, the value store.AuthAppPassword looks up. The secret is
// CSPRNG output, so it needs no key stretching and an indexed match beats a
// per-row compare on every request.
func HashAppPassword(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
