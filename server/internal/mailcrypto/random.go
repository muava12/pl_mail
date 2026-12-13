package mailcrypto

import "crypto/rand"

// readRandomForSalt is one random draw for salt and token: the package keeps
// its randomness in one place, the same way the reference keeps the keyring's
// secrets in one.
func readRandomForSalt(b []byte) (int, error) { return rand.Read(b) }
