// Command nestbox-release makes the release signing key and signs and
// verifies a release's SHA256SUMS. The release workflow runs it; the
// private key reaches it only through NESTBOX_RELEASE_SIGNING_KEY.
//
//	nestbox-release keygen
//	nestbox-release sign --version X.Y.Z --sums FILE --out FILE
//	nestbox-release verify --version X.Y.Z --sums FILE --sig FILE [--key BASE64]
//
// Exit status: 0 done, 1 failed, 2 usage error.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"

	"nestbox/internal/releases"
)

const signingKeyEnv = "NESTBOX_RELEASE_SIGNING_KEY"

var versionShape = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, releases.BuiltinKeys, os.Stdout, os.Stderr))
}

const usage = `usage:
  nestbox-release keygen
  nestbox-release sign --version X.Y.Z --sums FILE --out FILE
  nestbox-release verify --version X.Y.Z --sums FILE --sig FILE [--key BASE64]
`

// run is main without the process: getenv and keys are injected so tests
// can give it a signing key and a list of built-in keys.
func run(args []string, getenv func(string) string, keys func() ([]ed25519.PublicKey, error), stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "keygen":
		return keygen(stdout, stderr)
	case "sign":
		return sign(args[1:], getenv, stderr)
	case "verify":
		return verify(args[1:], keys, stdout, stderr)
	}
	fmt.Fprint(stderr, usage)
	return 2
}

func keygen(stdout, stderr io.Writer) int {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		fmt.Fprintf(stderr, "nestbox-release: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "private %s\npublic %s\nid %s\n",
		base64.StdEncoding.EncodeToString(priv), base64.StdEncoding.EncodeToString(pub), releases.KeyID(pub))
	return 0
}

// parseFlags parses a subcommand's flags (every one a string, "" when not
// given) and checks the required ones and the version's shape; ok is false on
// a usage error (already reported). Every subcommand takes --version.
func parseFlags(name string, args []string, stderr io.Writer, required, optional []string) (map[string]string, bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	names := append(append([]string{}, required...), optional...)
	vals := make(map[string]string, len(names))
	for _, n := range names {
		fs.Func(n, "", func(s string) error { vals[n] = s; return nil })
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, usage)
		return nil, false
	}
	for _, r := range required {
		if vals[r] == "" {
			fmt.Fprintf(stderr, "nestbox-release %s: --%s is required\n", name, r)
			return nil, false
		}
	}
	if !versionShape.MatchString(vals["version"]) {
		fmt.Fprintf(stderr, "nestbox-release %s: version %q is not X.Y.Z\n", name, vals["version"])
		return nil, false
	}
	return vals, true
}

func sign(args []string, getenv func(string) string, stderr io.Writer) int {
	v, ok := parseFlags("sign", args, stderr, []string{"version", "sums", "out"}, nil)
	if !ok {
		return 2
	}
	raw := getenv(signingKeyEnv)
	if raw == "" {
		fmt.Fprintf(stderr, "nestbox-release sign: %s is not set\n", signingKeyEnv)
		return 1
	}
	priv, err := releases.ParsePrivateKey(raw)
	if err != nil {
		// The error never carries the key's text.
		fmt.Fprintf(stderr, "nestbox-release sign: %s: %v\n", signingKeyEnv, err)
		return 1
	}
	sums, err := os.ReadFile(v["sums"])
	if err != nil {
		fmt.Fprintf(stderr, "nestbox-release sign: %v\n", err)
		return 1
	}
	line := releases.SigLine(priv, v["version"], sums) + "\n"
	f, err := os.OpenFile(v["out"], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		fmt.Fprintf(stderr, "nestbox-release sign: %v\n", err)
		return 1
	}
	if _, err := f.WriteString(line); err != nil {
		f.Close()
		fmt.Fprintf(stderr, "nestbox-release sign: %v\n", err)
		return 1
	}
	if err := f.Close(); err != nil {
		fmt.Fprintf(stderr, "nestbox-release sign: %v\n", err)
		return 1
	}
	return 0
}

func verify(args []string, builtin func() ([]ed25519.PublicKey, error), stdout, stderr io.Writer) int {
	v, ok := parseFlags("verify", args, stderr, []string{"version", "sums", "sig"}, []string{"key"})
	if !ok {
		return 2
	}
	var keys []ed25519.PublicKey
	if v["key"] != "" {
		k, err := releases.ParseKey(v["key"])
		if err != nil {
			fmt.Fprintf(stderr, "nestbox-release verify: %v\n", err)
			return 1
		}
		keys = []ed25519.PublicKey{k}
	} else {
		var err error
		if keys, err = builtin(); err != nil {
			fmt.Fprintf(stderr, "nestbox-release verify: %v\n", err)
			return 1
		}
		if len(keys) == 0 {
			fmt.Fprintln(stderr, "nestbox-release verify: no release key is built into this commit")
			return 1
		}
	}
	sums, err := os.ReadFile(v["sums"])
	if err != nil {
		fmt.Fprintf(stderr, "nestbox-release verify: %v\n", err)
		return 1
	}
	sig, err := os.ReadFile(v["sig"])
	if err != nil {
		fmt.Fprintf(stderr, "nestbox-release verify: %v\n", err)
		return 1
	}
	if err := releases.Verify(sig, v["version"], sums, keys); err != nil {
		if errors.Is(err, releases.ErrUnsigned) {
			fmt.Fprintln(stderr, "nestbox-release verify: no line is signed by a trusted key")
		} else {
			fmt.Fprintf(stderr, "nestbox-release verify: %v\n", err)
		}
		return 1
	}
	fmt.Fprintf(stdout, "verified %s\n", v["version"])
	return 0
}
