// Package releases reads nestbox's own published releases: the signature
// that makes a release usable, the highest published version, and this
// host's executable of a version, verified against its signed line.
package releases

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// A release is signed over these bytes: a fixed first line naming the
// format, the version, then SHA256SUMS exactly as published. Binding the
// version stops an old signature from being replayed onto a new tag.
const sigHeader = "nestbox release signature 1\n"

// ErrUnsigned means no line of the signature file names a trusted key;
// ErrBadSignature means one does but none of those lines verifies.
var (
	ErrUnsigned     = errors.New("no signature by a trusted release key")
	ErrBadSignature = errors.New("the release signature does not verify")
)

// SignedMessage returns the bytes a release signature covers.
func SignedMessage(version string, sums []byte) []byte {
	msg := make([]byte, 0, len(sigHeader)+len(version)+9+len(sums))
	msg = append(msg, sigHeader...)
	msg = append(msg, "version "+version+"\n"...)
	return append(msg, sums...)
}

// KeyID names a public key in a signature line: the first 16 lowercase hex
// digits of the SHA-256 of its 32 bytes.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])[:16]
}

// SigLine signs a release and returns one signature-file line, without the
// trailing newline: "ed25519 <key id> <standard base64>".
func SigLine(priv ed25519.PrivateKey, version string, sums []byte) string {
	pub := priv.Public().(ed25519.PublicKey)
	sig := ed25519.Sign(priv, SignedMessage(version, sums))
	return "ed25519 " + KeyID(pub) + " " + base64.StdEncoding.EncodeToString(sig)
}

// Verify checks a signature file against the trusted keys. Lines are split
// on LF only, and a line holding a CR never verifies. Lines of another
// algorithm or for an unknown key are skipped; any verifying line is enough,
// which is how a release signed by both the old and the new key works during
// a key change.
func Verify(sig []byte, version string, sums []byte, keys []ed25519.PublicKey) error {
	byID := make(map[string]ed25519.PublicKey, len(keys))
	for _, k := range keys {
		byID[KeyID(k)] = k
	}
	msg := SignedMessage(version, sums)
	named := false
	for _, line := range strings.Split(string(sig), "\n") {
		if strings.ContainsRune(line, '\r') { // the base64 decoder would skip it
			continue
		}
		f := strings.Split(line, " ")
		if len(f) != 3 || f[0] != "ed25519" {
			continue
		}
		pub, ok := byID[f[1]]
		if !ok {
			continue
		}
		named = true
		raw, err := base64.StdEncoding.DecodeString(f[2])
		if err == nil && len(raw) == ed25519.SignatureSize && ed25519.Verify(pub, msg, raw) {
			return nil
		}
	}
	if named {
		return ErrBadSignature
	}
	return ErrUnsigned
}

// ParseKey decodes a public key in the form keygen prints (standard base64
// of the 32 bytes).
func ParseKey(b64 string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, fmt.Errorf("release key: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("release key: %d bytes, want %d", len(raw), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(raw), nil
}

// ParsePrivateKey decodes a private key in the form keygen prints (standard
// base64 of the 64 bytes). Its errors never carry the key's text.
func ParsePrivateKey(b64 string) (ed25519.PrivateKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, errors.New("signing key: not base64")
	}
	if len(raw) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("signing key: %d bytes, want %d", len(raw), ed25519.PrivateKeySize)
	}
	return ed25519.PrivateKey(raw), nil
}

// builtinKeys holds the public keys (standard base64) that may sign nestbox
// releases. A build with none refuses every release as unsigned, and the
// release workflow's self-check fails before anything is published. During a
// key change it holds both the old and the new key.
var builtinKeys = []string{"e565WdsCR+n35p/03Qoz+sZTfqwqKoS8LOkZST0JijY="}

// BuiltinKeys returns the keys this program trusts. An entry that does not
// decode is an error rather than a silently smaller list.
func BuiltinKeys() ([]ed25519.PublicKey, error) {
	keys := make([]ed25519.PublicKey, 0, len(builtinKeys))
	for i, b64 := range builtinKeys {
		k, err := ParseKey(b64)
		if err != nil {
			return nil, fmt.Errorf("release key %d: %w", i+1, err)
		}
		keys = append(keys, k)
	}
	return keys, nil
}

// ValidVersion says whether v is a release version: X.Y.Z, decimal numbers
// without leading zeros, safe as a folder name.
func ValidVersion(v string) bool {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 9 || (len(p) > 1 && p[0] == '0') || strings.Trim(p, "0123456789") != "" {
			return false
		}
	}
	return true
}

// Compare orders two versions by their numbers: -1, 0 or 1. A version that
// is not valid sorts below every valid one.
func Compare(a, b string) int {
	va, vb := ValidVersion(a), ValidVersion(b)
	switch {
	case !va && !vb:
		return 0
	case !va:
		return -1
	case !vb:
		return 1
	}
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range 3 {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}
