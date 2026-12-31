// Package update checks for a new Sambly release, installs it and goes back
// to the old one if the new one doesn't work.
//
// A release is one program file per platform plus release.json, which names
// the version and each file's checksum, and release.json.sig, an Ed25519
// signature of it. The public key is part of the program; the private one
// never leaves the maintainer's machine (not GitHub either), so neither a
// stolen GitHub account nor a tampered download can put code on a server.
package update

import (
	"crypto/ed25519"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

//go:embed release.pub
var releaseKey string

const (
	ManifestName  = "release.json"
	SignatureName = "release.json.sig"
	maxManifest   = 64 << 10
	maxProgram    = 200 << 20
)

// Manifest is release.json.
type Manifest struct {
	Version string          `json:"version"` // without the tag's "v"
	Files   map[string]File `json:"files"`   // by "linux-amd64", "linux-arm64"
}

type File struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

var (
	versionPattern = regexp.MustCompile(`^(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})$`)
	namePattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,80}$`)
	sumPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)

	ErrSignature = errors.New("update: the release is not signed with Sambly's key")
	ErrManifest  = errors.New("update: the release description is not valid")
)

// Platform is this machine's key in Manifest.Files.
func Platform() string { return runtime.GOOS + "-" + runtime.GOARCH }

// ValidVersion reports whether v is a released version such as 1.2.3.
func ValidVersion(v string) bool { return versionPattern.MatchString(v) }

// Newer reports whether a is a later version than b. Both must be valid.
func Newer(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range 3 {
		n, _ := strconv.Atoi(x[i])
		m, _ := strconv.Atoi(y[i])
		if n != m {
			return n > m
		}
	}
	return false
}

// ParseKey reads a base64 Ed25519 public key.
func ParseKey(s string) (ed25519.PublicKey, bool) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	return raw, err == nil && len(raw) == ed25519.PublicKeySize
}

// readManifest checks the signature before looking at anything else.
func readManifest(key ed25519.PublicKey, data, signature []byte) (Manifest, error) {
	var m Manifest
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(signature)))
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, data, sig) {
		return m, ErrSignature
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("%w: %v", ErrManifest, err)
	}
	if !ValidVersion(m.Version) {
		return m, ErrManifest
	}
	for _, f := range m.Files {
		if !namePattern.MatchString(f.Name) || !sumPattern.MatchString(f.SHA256) || f.Size <= 0 || f.Size > maxProgram {
			return m, ErrManifest
		}
	}
	return m, nil
}
