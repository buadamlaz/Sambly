package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters. Memory is deliberately modest (Sambly targets small
// home-server hardware) while staying well above OWASP's minimum guidance.
const (
	argonMemoryKiB  = 64 * 1024
	argonIterations = 3
	argonThreads    = 2
	argonSaltLen    = 16
	argonKeyLen     = 32
)

// argonSlots bounds how many hashes are computed at once: each takes 64 MiB,
// and the login form is open to anyone who can reach the server.
var argonSlots = make(chan struct{}, 2)

// knownSlot is for whoever has signed in from the same address before. A
// flood of attempts from elsewhere then can't make them wait.
var knownSlot = make(chan struct{}, 1)

func argonKey(slots chan struct{}, password string, salt []byte, iterations, memory uint32, threads uint8, keyLen uint32) []byte {
	slots <- struct{}{}
	defer func() { <-slots }()
	return argon2.IDKey([]byte(password), salt, iterations, memory, threads, keyLen)
}

// HashPassword returns a self-describing Argon2id hash string safe to store
// in the database. It never returns the plaintext password.
func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: generating salt: %w", err)
	}
	hash := argonKey(argonSlots, password, salt, argonIterations, argonMemoryKiB, argonThreads, argonKeyLen)

	encoded := fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemoryKiB, argonIterations, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash))
	return encoded, nil
}

// VerifyPassword reports whether password matches the given Argon2id hash
// string previously produced by HashPassword. Comparison is constant-time.
func VerifyPassword(encoded, password string) (bool, error) {
	return verify(argonSlots, encoded, password)
}

// VerifyKnown is VerifyPassword for an address its user has signed in from
// before (see knownSlot).
func VerifyKnown(encoded, password string) (bool, error) {
	return verify(knownSlot, encoded, password)
}

func verify(slots chan struct{}, encoded, password string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, fmt.Errorf("auth: unrecognized password hash format")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil {
		return false, fmt.Errorf("auth: parsing hash version: %w", err)
	}
	if version != argon2.Version {
		return false, fmt.Errorf("auth: unsupported argon2 version %d", version)
	}
	var memory uint32
	var iterations uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &threads); err != nil {
		return false, fmt.Errorf("auth: parsing hash parameters: %w", err)
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, fmt.Errorf("auth: decoding salt: %w", err)
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, fmt.Errorf("auth: decoding hash: %w", err)
	}

	got := argonKey(slots, password, salt, iterations, memory, threads, uint32(len(want)))
	if subtle.ConstantTimeCompare(got, want) == 1 {
		return true, nil
	}
	return false, nil
}
