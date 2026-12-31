// Command nestbox-release makes the release signing key, signs and verifies
// a release's SHA256SUMS, and writes and checks its release.json. The release
// workflow and its scripts run it; the private key reaches it only through
// NESTBOX_RELEASE_SIGNING_KEY.
//
//	nestbox-release keygen
//	nestbox-release sign --version X.Y.Z --sums FILE --out FILE
//	nestbox-release verify --version X.Y.Z --sums FILE --sig FILE [--key BASE64]
//	nestbox-release info --version X.Y.Z --out FILE
//	nestbox-release check-info --version X.Y.Z --dir FOLDER [--earlier FOLDER]
//
// Exit status: 0 done, 1 failed, 2 usage error.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"debug/buildinfo"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"nestbox/internal/claudecli"
	"nestbox/internal/releases"
	"nestbox/internal/releases/choice"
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
  nestbox-release info --version X.Y.Z --out FILE
  nestbox-release check-info --version X.Y.Z --dir FOLDER [--earlier FOLDER]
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
	case "info":
		return info(args[1:], stderr)
	case "check-info":
		return checkInfo(args[1:], stderr)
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
	if err := writeNew(v["out"], []byte(line)); err != nil {
		fmt.Fprintf(stderr, "nestbox-release sign: %v\n", err)
		return 1
	}
	return 0
}

// writeNew writes b to the file path, which must not exist yet.
func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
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

// declares is what this program declares of itself; tests replace it.
var declares = releases.Declared

// declared is the release.json of this program published as version, as the
// file holds it.
func declared(version string) ([]byte, error) {
	b, err := json.MarshalIndent(declares(version, claudecli.MinVersion.String()), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func info(args []string, stderr io.Writer) int {
	v, ok := parseFlags("info", args, stderr, []string{"version", "out"}, nil)
	if !ok {
		return 2
	}
	b, err := declared(v["version"])
	if err == nil {
		err = writeNew(v["out"], b)
	}
	if err != nil {
		fmt.Fprintf(stderr, "nestbox-release info: %v\n", err)
		return 1
	}
	return 0
}

func checkInfo(args []string, stderr io.Writer) int {
	v, ok := parseFlags("check-info", args, stderr, []string{"version", "dir"}, []string{"earlier"})
	if !ok {
		return 2
	}
	err := checkFolder(v["dir"], v["version"])
	if err == nil && v["earlier"] != "" {
		now := declares(v["version"], "")
		var earlier map[string]releases.Info
		if earlier, err = earlierReleases(v["earlier"], v["version"]); err == nil {
			err = errors.Join(checkEarlier(earlier, now), checkWays(earlier, now))
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "nestbox-release check-info: %v\n", err)
		return 1
	}
	return 0
}

// checkFolder checks the release.json in the release folder dir: it is of
// version and reaches back no further than that, it names exactly the
// executables that are there, none by a former name and each for the platform
// it was built for, and it is what this program declares.
func checkFolder(dir, version string) error {
	got, err := os.ReadFile(filepath.Join(dir, releases.InfoAsset))
	if err != nil {
		return err
	}
	in, err := releases.ParseInfo(got, version)
	if err != nil {
		return err
	}
	for name, v := range map[string]string{"minimum_compatible": in.MinimumCompatible, "converts_from": in.ConvertsFrom} {
		if releases.Compare(v, version) > 0 {
			return fmt.Errorf("%s gives %s as %s, above %s itself", releases.InfoAsset, name, v, version)
		}
	}
	if err := checkNames(in); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var there []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "nestbox") {
			there = append(there, e.Name())
		}
	}
	var named []string
	for _, f := range in.Files {
		named = append(named, f)
	}
	slices.Sort(named)
	for _, f := range named {
		if !slices.Contains(there, f) {
			return fmt.Errorf("%s names %s, which is not there", releases.InfoAsset, f)
		}
	}
	for _, f := range there {
		if !slices.Contains(named, f) {
			return fmt.Errorf("%s does not name %s", releases.InfoAsset, f)
		}
	}
	for p, f := range in.Files {
		built, err := platformOf(filepath.Join(dir, f))
		if err != nil {
			return err
		}
		if built != p {
			return fmt.Errorf("%s names %s for %s, and it was built for %s", releases.InfoAsset, f, p, built)
		}
	}
	want, err := declared(version)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return errors.New(releases.InfoAsset + " is not what the program at this commit declares")
	}
	return nil
}

// checkNames refuses a release whose executables have the names that the
// releases before 0.5.0 gave them. Nestbox 0.4.0 reads no release.json and
// finds its executable by that name alone, so it would take a release that
// does not convert its data; by another name it takes none.
func checkNames(in releases.Info) error {
	for _, f := range in.Files {
		for _, p := range releases.Platforms {
			if f == releases.FormerAsset(p) {
				return fmt.Errorf("%s names %s, a name of the releases before 0.5.0, by which nestbox 0.4.0 would take a release "+
					"that does not convert its data; an executable is named %s", releases.InfoAsset, f, releases.AssetName(in.Version, "<os>-<arch>"))
			}
		}
	}
	return nil
}

// earlierReleases is what the releases below version declare, whose release.json is in the
// folder dir, each as <version>.json.
func earlierReleases(dir, version string) (map[string]releases.Info, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]releases.Info{}
	for _, e := range entries {
		v, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		was, err := releases.ParseInfo(b, v)
		if err != nil {
			return nil, fmt.Errorf("of the earlier release %s: %w", v, err)
		}
		if releases.Compare(v, version) < 0 {
			out[v] = was
		}
	}
	return out, nil
}

// checkEarlier holds now against the earlier releases. A host comes from any of them
// from minimum_compatible on with its services running, and goes back to it on
// the data as it is then: none of them may read a lower form of a stored format
// than now does.
func checkEarlier(earlier map[string]releases.Info, now releases.Info) error {
	last, why := "", "" // the highest one that reads a lower form
	for v, was := range earlier {
		if releases.Compare(v, now.MinimumCompatible) < 0 {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(now.Reads)) {
			if form, used := was.Reads[name]; used && form < now.Reads[name] && releases.Compare(v, last) > 0 {
				last, why = v, fmt.Sprintf("%s reads the form %d of %s and %s only %d", now.Version, now.Reads[name], name, v, form)
			}
		}
	}
	if last != "" {
		return fmt.Errorf("%s, so a host cannot go back to %s with its data as it is: minimum_compatible is %s and has to be above %s",
			why, last, now.MinimumCompatible, last)
	}
	return nil
}

// firstWithAWay is the version from which on every release's data comes to each later one by
// updates alone. scripts/check-release.sh gathers the earlier releases from it on.
const firstWithAWay = "0.4.1"

// checkWays refuses now where the data of an earlier release from firstWithAWay on has no way
// to it, by the rule an installed nestbox goes by.
func checkWays(earlier map[string]releases.Info, now releases.Info) error {
	versions := slices.SortedFunc(maps.Keys(earlier), func(a, b string) int { return releases.Compare(b, a) })
	var without []string
	for _, v := range slices.Backward(versions) {
		if releases.Compare(v, firstWithAWay) < 0 {
			continue
		}
		_, ok, err := choice.Way(v, now, versions, func(v string) (releases.Info, error) { return earlier[v], nil })
		if err != nil {
			return err
		}
		if !ok {
			without = append(without, v)
		}
	}
	if len(without) == 0 {
		return nil
	}
	return fmt.Errorf("the data of %s has no way to %s, which converts data from %s on, and no release between them leads to it: "+
		"%s has to convert from %s on, or a release below it that does, and that leads to it, has to be published first",
		strings.Join(without, ", "), now.Version, now.ConvertsFrom, now.Version, without[0])
}

// platformOf reads the platform an executable was built for from what Go
// records in it; tests replace it.
var platformOf = func(path string) (string, error) {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return "", err
	}
	set := map[string]string{}
	for _, s := range info.Settings {
		set[s.Key] = s.Value
	}
	return set["GOOS"] + "-" + set["GOARCH"], nil
}
