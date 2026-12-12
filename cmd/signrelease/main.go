package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/hotpatch"
)

type manifest struct {
	SchemaVersion int                `json:"schemaVersion"`
	Version       string             `json:"version"`
	Channel       string             `json:"channel"`
	Name          string             `json:"name,omitempty"`
	Notes         string             `json:"notes,omitempty"`
	PublishedAt   string             `json:"publishedAt"`
	Artifacts     []manifestArtifact `json:"artifacts"`
}

type manifestArtifact struct {
	URL           string `json:"url"`
	Filename      string `json:"filename"`
	Filetype      string `json:"filetype,omitempty"`
	Size          int64  `json:"size"`
	Platform      string `json:"platform"`
	Arch          string `json:"arch,omitempty"`
	DigestAlgo    string `json:"digestAlgo"`
	Digest        string `json:"digest"`
	SignatureAlgo string `json:"signatureAlgo"`
	Signature     string `json:"signature"`
}

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		var usage usageError
		if errors.As(err, &usage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

type usageError struct{ error }

func run(args []string) error {
	flags := flag.NewFlagSet("signrelease", flag.ContinueOnError)
	mode := flags.String("mode", "release", "signing mode (release or hotpatch)")
	genKeyDir := flags.String("gen-key", "", "generate a new ed25519 release signing keypair into this directory")
	privKeyPath := flags.String("key", "", "path to ed25519 private key file (hex or base64)")
	version := flags.String("version", "", "release semver (without v prefix, e.g. 1.0.1)")
	channel := flags.String("channel", "stable", "release channel (stable or preview)")
	name := flags.String("name", "", "release display title")
	notes := flags.String("notes", "", "release notes text")
	notesFile := flags.String("notes-file", "", "path to file containing release notes")
	baseURL := flags.String("base-url", "", "optional base URL prepended to artifact filenames")
	outPath := flags.String("out", "", "output manifest path (defaults to update-manifest.json or hotpatch-manifest.json)")
	bundleVersion := flags.String("bundle-version", "", "hotpatch bundle version")
	minCore := flags.String("min-core", "", "minimum compatible core version")
	maxCore := flags.String("max-core", "", "maximum compatible core version (optional)")
	components := flags.String("components", "", "comma-separated hotpatch components")
	tarball := flags.String("tarball", "", "path to the hotpatch tar.gz")
	var artifacts stringList
	flags.Var(&artifacts, "artifact", "artifact spec platform:arch:filepath[:url] (repeatable)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError{err}
	}
	if *genKeyDir != "" {
		return generateKeypair(*genKeyDir)
	}
	if *privKeyPath == "" {
		return usageError{errors.New("-key is required")}
	}
	switch *mode {
	case "release":
		if *version == "" || len(artifacts) == 0 {
			return usageError{errors.New("release mode requires -version and -artifact platform:arch:filepath[:url]")}
		}
		if *outPath == "" {
			*outPath = "update-manifest.json"
		}
	case "hotpatch":
		if *bundleVersion == "" || *minCore == "" || *components == "" || *tarball == "" {
			return usageError{errors.New("hotpatch mode requires -bundle-version, -min-core, -components and -tarball")}
		}
		if *outPath == "" {
			*outPath = "hotpatch-manifest.json"
		}
	default:
		return usageError{fmt.Errorf("unknown signing mode %q", *mode)}
	}
	priv, err := loadPrivateKey(*privKeyPath)
	if err != nil {
		return err
	}
	releaseNotes := *notes
	if *notesFile != "" {
		raw, err := os.ReadFile(*notesFile)
		if err != nil {
			return err
		}
		releaseNotes = strings.TrimSpace(string(raw))
	}
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
		return err
	}
	publishedAt := time.Now().UTC().Format(time.RFC3339)
	if *mode == "hotpatch" {
		m := hotpatch.Manifest{
			SchemaVersion: 1, BundleVersion: strings.TrimSpace(*bundleVersion), Channel: strings.TrimSpace(*channel),
			MinCoreVersion: strings.TrimSpace(*minCore), MaxCoreVersion: strings.TrimSpace(*maxCore),
			Notes: releaseNotes, PublishedAt: publishedAt, Components: strings.Split(*components, ","),
		}
		for i := range m.Components {
			m.Components[i] = strings.TrimSpace(m.Components[i])
		}
		return signHotpatch(priv, m, *tarball, *baseURL, *outPath)
	}
	m := manifest{
		SchemaVersion: 1, Version: strings.TrimPrefix(strings.TrimSpace(*version), "v"), Channel: strings.TrimSpace(*channel),
		Name: strings.TrimSpace(*name), Notes: releaseNotes, PublishedAt: publishedAt,
	}
	if m.Name == "" {
		m.Name = "KimiWork + " + m.Version
	}
	for _, spec := range artifacts {
		artifact, err := signArtifactSpec(priv, spec, *baseURL)
		if err != nil {
			return err
		}
		if err = writeSignature(*outPath, artifact.Filename, artifact.Signature); err != nil {
			return err
		}
		m.Artifacts = append(m.Artifacts, artifact)
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeManifest(*outPath, raw, len(m.Artifacts))
}

func signHotpatch(priv ed25519.PrivateKey, m hotpatch.Manifest, tarball, baseURL, outPath string) error {
	file, err := os.Open(tarball)
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, hotpatch.MaxArchiveSize+1))
	if err != nil {
		return err
	}
	if err = hotpatch.ValidateArchive(data, m.Components); err != nil {
		return err
	}
	digest := sha256.Sum256(data)
	m.Artifact = signedArtifact(priv, filepath.Base(tarball), "", baseURL, int64(len(data)), digest[:])
	if err = m.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if len(raw)+1 > hotpatch.MaxManifestSize {
		return errors.New("hotpatch manifest exceeds 1 MiB")
	}
	if err = writeSignature(outPath, m.Artifact.Filename, m.Artifact.Signature); err != nil {
		return err
	}
	return writeManifest(outPath, raw, 1)
}

func writeSignature(outPath, filename, signature string) error {
	return os.WriteFile(filepath.Join(filepath.Dir(outPath), filename+".sig"), []byte(signature+"\n"), 0o644)
}

func writeManifest(outPath string, data []byte, artifacts int) error {
	if err := os.WriteFile(outPath, append(data, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("Signed manifest %s (%d artifacts)\n", outPath, artifacts)
	return nil
}

func generateKeypair(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("invalid signing directory")
	}
	privPath := filepath.Join(dir, "ed25519.key")
	pubPath := filepath.Join(dir, "ed25519.pub")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	defer clear(priv)
	create := func(path string, key []byte, mode os.FileMode) error {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(file, "%x\n", key)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(path)
		}
		return err
	}
	if err := create(privPath, priv, 0o600); err != nil {
		return err
	}
	if err := create(pubPath, pub, 0o644); err != nil {
		_ = os.Remove(privPath)
		return err
	}
	fmt.Printf("Generated Ed25519 update signing keypair:\n  Public (hex): %s\n  Public file:  %s\n  Private file: %s\n", hex.EncodeToString(pub), pubPath, privPath)
	return nil
}

func loadPrivateKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(string(raw))
	if b, err := hex.DecodeString(text); err == nil && len(b) == ed25519.PrivateKeySize {
		return ed25519.PrivateKey(b), nil
	}
	if b, err := base64.StdEncoding.DecodeString(text); err == nil && len(b) == ed25519.PrivateKeySize {
		return ed25519.PrivateKey(b), nil
	}
	return nil, fmt.Errorf("invalid ed25519 private key in %s", path)
}

func signArtifactSpec(priv ed25519.PrivateKey, spec, baseURL string) (manifestArtifact, error) {
	// Format: platform:arch:filepath[:url] (note Windows paths are unlikely here; split max 4 with care for http(s)://)
	first := strings.IndexByte(spec, ':')
	if first < 0 {
		return manifestArtifact{}, fmt.Errorf("invalid artifact spec %q", spec)
	}
	platformName := spec[:first]
	rest := spec[first+1:]
	second := strings.IndexByte(rest, ':')
	if second < 0 {
		return manifestArtifact{}, fmt.Errorf("invalid artifact spec %q", spec)
	}
	archName := rest[:second]
	pathAndURL := rest[second+1:]

	filePath := pathAndURL
	artURL := ""
	if idx := strings.Index(pathAndURL, ":http://"); idx >= 0 {
		filePath = pathAndURL[:idx]
		artURL = pathAndURL[idx+1:]
	} else if idx := strings.Index(pathAndURL, ":https://"); idx >= 0 {
		filePath = pathAndURL[:idx]
		artURL = pathAndURL[idx+1:]
	}

	f, err := os.Open(filePath)
	if err != nil {
		return manifestArtifact{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return manifestArtifact{}, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return manifestArtifact{}, err
	}
	filename := filepath.Base(filePath)
	proof := signedArtifact(priv, filename, artURL, baseURL, info.Size(), h.Sum(nil))
	return manifestArtifact{
		URL:           proof.URL,
		Filename:      proof.Filename,
		Filetype:      strings.TrimPrefix(strings.ToLower(filepath.Ext(filename)), "."),
		Size:          proof.Size,
		Platform:      platformName,
		Arch:          archName,
		DigestAlgo:    proof.DigestAlgo,
		Digest:        proof.Digest,
		SignatureAlgo: proof.SignatureAlgo,
		Signature:     proof.Signature,
	}, nil
}

func signedArtifact(priv ed25519.PrivateKey, filename, artURL, baseURL string, size int64, digest []byte) hotpatch.Artifact {
	if artURL == "" {
		artURL = filename
		if baseURL != "" {
			artURL = strings.TrimRight(baseURL, "/") + "/" + filename
		}
	}
	return hotpatch.Artifact{
		URL: artURL, Filename: filename, Size: size,
		DigestAlgo: "sha256", Digest: base64.StdEncoding.EncodeToString(digest),
		SignatureAlgo: "ed25519", Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, digest)),
	}
}
