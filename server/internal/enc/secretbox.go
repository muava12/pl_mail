// Package enc reads the reference's encrypted values.
//
// The PHP server stores a secret as "enc:v1:" + base64(nonce || ciphertext), where
// the cipher is sodium_crypto_secretbox (XSalsa20-Poly1305, 24-byte nonce, the
// 16-byte MAC in front of the box) and the key is APP_ENCRYPTION_KEY, base64 of 32
// bytes (Encryptor.php:29, 85-110). Go's nacl/secretbox is the same construction,
// so a value written by the PHP server opens here without a migration.
package enc

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"golang.org/x/crypto/nacl/secretbox"
)

// Prefix marks an encrypted value. Anything else is plaintext.
const Prefix = "enc:v1:"

const (
	nonceSize = 24
	keySize   = 32
)

// ErrNotEncrypted means the value carries no prefix, so it is already plaintext.
var ErrNotEncrypted = errors.New("value is not encrypted")

var (
	keyOnce sync.Once
	key     [keySize]byte
	keyErr  error
)

// KeyFromEnv loads APP_ENCRYPTION_KEY once per process.
func KeyFromEnv() ([keySize]byte, error) {
	keyOnce.Do(func() {
		raw := strings.TrimSpace(os.Getenv("APP_ENCRYPTION_KEY"))
		if raw == "" {
			keyErr = errors.New("APP_ENCRYPTION_KEY is not set")
			return
		}
		decoded, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			keyErr = fmt.Errorf("APP_ENCRYPTION_KEY is not base64: %w", err)
			return
		}
		if len(decoded) != keySize {
			keyErr = fmt.Errorf("APP_ENCRYPTION_KEY is %d bytes, want %d", len(decoded), keySize)
			return
		}
		copy(key[:], decoded)
	})
	return key, keyErr
}

// HasPrefix reports whether a stored value needs opening.
func HasPrefix(v string) bool { return strings.HasPrefix(v, Prefix) }

// Open decrypts one value with the process key. A value without the prefix is
// returned unchanged, which is what the reference does: plaintext is legal.
func Open(value string) (string, error) {
	if !HasPrefix(value) {
		return value, nil
	}
	k, err := KeyFromEnv()
	if err != nil {
		return "", err
	}
	return OpenWithKey(value, k)
}

// OpenWithKey is Open against an explicit key, for tests and for callers that
// manage their own.
func OpenWithKey(value string, k [keySize]byte) (string, error) {
	if !HasPrefix(value) {
		return value, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, Prefix))
	if err != nil {
		return "", fmt.Errorf("enc: payload is not base64: %w", err)
	}
	if len(raw) < nonceSize+secretbox.Overhead {
		return "", fmt.Errorf("enc: payload is %d bytes, too short", len(raw))
	}
	var nonce [nonceSize]byte
	copy(nonce[:], raw[:nonceSize])
	box := raw[nonceSize:]

	out, ok := secretbox.Open(nil, box, &nonce, &k)
	if !ok {
		// Authentication failed: wrong key, or the value was altered. Neither is
		// recoverable here, and returning garbage instead would hide it.
		return "", errors.New("enc: authentication failed (wrong key or altered value)")
	}
	return string(out), nil
}

// Seal is the inverse, used by fixtures and by any future write path. It exists so
// tests can build a value the PHP server would accept, not only one this package
// wrote.
func Seal(plaintext string, k [keySize]byte) (string, error) {
	var nonce [nonceSize]byte
	if _, err := readRandom(nonce[:]); err != nil {
		return "", err
	}
	box := secretbox.Seal(nil, []byte(plaintext), &nonce, &k)
	return Prefix + base64.StdEncoding.EncodeToString(append(nonce[:], box...)), nil
}

func readRandom(b []byte) (int, error) { return rand.Read(b) }
