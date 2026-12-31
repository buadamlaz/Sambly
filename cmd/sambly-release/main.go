// Command sambly-release makes a signed release (see docs/RELEASE.md):
//
//	sambly-release keygen <private key file>
//	sambly-release build <version> <private key file>
//
// Run it from the repository's root, through scripts/release.sh.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/buadamlaz/sambly/internal/update"
)

const (
	publicKeyFile = "internal/update/release.pub"
	installerFile = "scripts/install.sh"
	outDir        = "dist"
)

func main() {
	var err error
	switch a := os.Args[1:]; {
	case len(a) == 2 && a[0] == "keygen":
		err = keygen(a[1])
	case len(a) == 3 && a[0] == "build":
		err = build(strings.TrimPrefix(a[1], "v"), a[2])
	default:
		err = errors.New("usage: sambly-release keygen <key file> | build <version> <key file>")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sambly-release:", err)
		os.Exit(1)
	}
}

func keygen(path string) error {
	if old, _ := os.ReadFile(publicKeyFile); len(strings.TrimSpace(string(old))) > 0 {
		return fmt.Errorf("%s already holds a key; installed copies accept only releases signed with that one", publicKeyFile)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// O_EXCL: never overwrite a key.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(f, base64.StdEncoding.EncodeToString(priv.Seed())); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.WriteFile(publicKeyFile, []byte(base64.StdEncoding.EncodeToString(pub)+"\n"), 0o644)
}

func build(version, keyPath string) error {
	if !update.ValidVersion(version) {
		return fmt.Errorf("%q is not a version like 1.2.3", version)
	}
	raw, err := os.ReadFile(keyPath)
	if err != nil {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return fmt.Errorf("%s is not a private key", keyPath)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pubText, err := os.ReadFile(publicKeyFile)
	if err != nil {
		return err
	}
	if pub, ok := update.ParseKey(string(pubText)); !ok || !pub.Equal(priv.Public()) {
		return fmt.Errorf("the private key doesn't belong to %s", publicKeyFile)
	}

	installer, err := os.ReadFile(installerFile)
	if err != nil {
		return err
	}
	if !strings.Contains(string(installer), "\nPUBLIC_KEY='"+strings.TrimSpace(string(pubText))+"'\n") {
		return fmt.Errorf("%s has another public key than %s", installerFile, publicKeyFile)
	}

	// Whoever gets the program gets its terms too, and those of the projects
	// built into it.
	license, err := os.ReadFile("LICENSE")
	if err != nil {
		return err
	}
	notices, err := os.ReadFile("THIRD_PARTY_NOTICES.md")
	if err != nil {
		return err
	}

	if err := os.RemoveAll(outDir); err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	m := update.Manifest{Version: version, Files: map[string]update.File{}}
	var sums strings.Builder
	for _, arch := range []string{"amd64", "arm64"} {
		name := "sambly-linux-" + arch
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags", "-s -w -X main.version="+version,
			"-o", filepath.Join(outDir, name), "./cmd/sambly")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("building %s: %w", name, err)
		}
		data, err := os.ReadFile(filepath.Join(outDir, name))
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		m.Files["linux-"+arch] = update.File{Name: name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
		fmt.Fprintf(&sums, "%x  %s\n", sum, name)
	}
	manifest, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	for name, data := range map[string][]byte{
		update.ManifestName:  manifest,
		update.SignatureName: []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, manifest)) + "\n"),
		"SHA256SUMS":         []byte(sums.String()),
		"install.sh":         installer,
		"LICENSE":            license,

		"THIRD_PARTY_NOTICES.md": notices,
	} {
		if err := os.WriteFile(filepath.Join(outDir, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
