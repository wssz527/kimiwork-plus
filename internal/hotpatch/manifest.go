package hotpatch

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	MaxManifestSize = 1 << 20
	MaxArchiveSize  = 8 << 20
	maxFileSize     = 4 << 20
	maxExpandedSize = 16 << 20
	maxFiles        = 128
)

type Manifest struct {
	SchemaVersion  int      `json:"schemaVersion"`
	BundleVersion  string   `json:"bundleVersion"`
	Channel        string   `json:"channel"`
	MinCoreVersion string   `json:"minCoreVersion"`
	MaxCoreVersion string   `json:"maxCoreVersion"`
	Notes          string   `json:"notes"`
	PublishedAt    string   `json:"publishedAt"`
	Components     []string `json:"components"`
	Artifact       Artifact `json:"artifact"`
}

type Artifact struct {
	URL           string `json:"url"`
	Filename      string `json:"filename"`
	Size          int64  `json:"size"`
	DigestAlgo    string `json:"digestAlgo"`
	Digest        string `json:"digest"`
	SignatureAlgo string `json:"signatureAlgo"`
	Signature     string `json:"signature"`
}

var (
	bundleVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){1,7}$`)
	channelPattern       = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	filenamePattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	coreVersionPattern   = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
	decimalPattern       = regexp.MustCompile(`^[0-9]+$`)
)

func validBundleVersion(v string) bool {
	return len(v) <= 64 && bundleVersionPattern.MatchString(v)
}

func validChannel(v string) bool {
	return len(v) <= 32 && channelPattern.MatchString(v)
}

func knownComponent(name string) bool {
	switch name {
	case "providers", "frontend", "injection", "compat":
		return true
	default:
		return false
	}
}

func (m Manifest) Validate() error {
	if m.SchemaVersion != 1 || !validBundleVersion(m.BundleVersion) || !validChannel(m.Channel) {
		return errors.New("invalid hotpatch schema, bundle version or channel")
	}
	if !validCoreVersion(m.MinCoreVersion) || (m.MaxCoreVersion != "" &&
		(!validCoreVersion(m.MaxCoreVersion) || compareCoreVersions(m.MinCoreVersion, m.MaxCoreVersion) > 0)) {
		return errors.New("invalid hotpatch core version range")
	}
	if _, err := time.Parse(time.RFC3339, m.PublishedAt); err != nil {
		return errors.New("invalid hotpatch publication time")
	}
	seen := make(map[string]bool, len(m.Components))
	for _, component := range m.Components {
		if !knownComponent(component) || seen[component] {
			return fmt.Errorf("invalid or duplicate hotpatch component %q", component)
		}
		seen[component] = true
	}
	if len(seen) == 0 {
		return errors.New("hotpatch components are required")
	}
	a := m.Artifact
	if a.URL == "" || len(a.Filename) > 255 || !filenamePattern.MatchString(a.Filename) ||
		strings.Contains(a.Filename, "..") || !strings.HasSuffix(a.Filename, ".tar.gz") ||
		a.Size <= 0 || a.Size > MaxArchiveSize || a.DigestAlgo != "sha256" || a.SignatureAlgo != "ed25519" {
		return errors.New("invalid hotpatch artifact")
	}
	_, _, err := a.proof()
	return err
}

func (a Artifact) proof() ([]byte, []byte, error) {
	digest, err := base64.StdEncoding.Strict().DecodeString(a.Digest)
	if err != nil || len(digest) != sha256.Size || base64.StdEncoding.EncodeToString(digest) != a.Digest {
		return nil, nil, errors.New("invalid hotpatch SHA-256 digest")
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(a.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize || base64.StdEncoding.EncodeToString(sig) != a.Signature {
		return nil, nil, errors.New("invalid hotpatch Ed25519 signature")
	}
	return digest, sig, nil
}

func (a Artifact) verify(data []byte, publicKey ed25519.PublicKey) error {
	if int64(len(data)) != a.Size || len(data) > MaxArchiveSize {
		return errors.New("hotpatch archive size mismatch")
	}
	digest, sig, err := a.proof()
	if err != nil {
		return err
	}
	actual := sha256.Sum256(data)
	if subtle.ConstantTimeCompare(actual[:], digest) != 1 {
		return errors.New("hotpatch archive SHA-256 digest mismatch")
	}
	if !ed25519.Verify(publicKey, actual[:], sig) {
		return errors.New("hotpatch archive Ed25519 signature verification failed")
	}
	return nil
}

func parseManifest(data []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("invalid hotpatch manifest JSON: %w", err)
	}
	return m, m.Validate()
}

func (m Manifest) compatible(core string) bool {
	return core == "development" || (validCoreVersion(core) && compareCoreVersions(core, m.MinCoreVersion) >= 0 &&
		(m.MaxCoreVersion == "" || compareCoreVersions(core, m.MaxCoreVersion) <= 0))
}

func validCoreVersion(v string) bool {
	matches := coreVersionPattern.FindStringSubmatch(v)
	if matches == nil {
		return false
	}
	for _, id := range strings.Split(matches[4], ".") {
		if len(id) > 1 && id[0] == '0' && decimalPattern.MatchString(id) {
			return false
		}
	}
	return true
}

func compareCoreVersions(a, b string) int {
	x, y := coreVersionPattern.FindStringSubmatch(a), coreVersionPattern.FindStringSubmatch(b)
	for i := 1; i <= 3; i++ {
		if n := compareDecimal(x[i], y[i]); n != 0 {
			return n
		}
	}
	if x[4] == "" || y[4] == "" {
		return strings.Compare(y[4], x[4])
	}
	left, right := strings.Split(x[4], "."), strings.Split(y[4], ".")
	for i := 0; i < min(len(left), len(right)); i++ {
		xNumber, yNumber := decimalPattern.MatchString(left[i]), decimalPattern.MatchString(right[i])
		switch {
		case xNumber && yNumber:
			if n := compareDecimal(left[i], right[i]); n != 0 {
				return n
			}
		case xNumber:
			return -1
		case yNumber:
			return 1
		default:
			if n := strings.Compare(left[i], right[i]); n != 0 {
				return n
			}
		}
	}
	return len(left) - len(right)
}

func compareDecimal(a, b string) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

func compareBundleVersions(a, b string) int {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < min(len(x), len(y)); i++ {
		if n := compareDecimal(x[i], y[i]); n != 0 {
			return n
		}
	}
	return len(x) - len(y)
}
