package hotpatch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/wssz527/kimiwork-plus/assets/injection"
)

const (
	rendererPath   = "injection/translation-renderer.v1.js"
	sidebarPath    = "injection/sidebar-menu.v1.js"
	predictionPath = "injection/prompt-prediction.v1.js"
)

// ValidateArchive checks that a bundle can be read by the runtime before it is signed.
func ValidateArchive(data []byte, components []string) error {
	_, err := decodeArchive(data, components)
	return err
}

func decodeArchive(data []byte, components []string) (map[string][]byte, error) {
	if len(data) == 0 || len(data) > MaxArchiveSize {
		return nil, errors.New("invalid compressed hotpatch size")
	}
	compressed := bytes.NewReader(data)
	gz, err := gzip.NewReader(compressed)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	gz.Multistream(false)
	// Allow tar headers and alignment outside the file contents limit.
	expanded := &io.LimitedReader{R: gz, N: maxExpandedSize + (1 << 20)}
	tarball := tar.NewReader(expanded)
	files := make(map[string][]byte)
	seenNames := make(map[string]bool)
	seenComponents := make(map[string]bool)
	allowedComponents := make(map[string]bool, len(components))
	for _, component := range components {
		allowedComponents[component] = true
	}
	var total int64
	for {
		header, err := tarball.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		name := header.Name
		component := componentForPath(name)
		if header.Typeflag != tar.TypeReg || len(header.PAXRecords) != 0 || header.Format == tar.FormatGNU ||
			component == "" || !allowedComponents[component] || seenNames[strings.ToLower(name)] {
			return nil, fmt.Errorf("invalid or duplicate hotpatch archive entry %q", name)
		}
		if header.Size < 0 || header.Size > maxFileSize || total+header.Size > maxExpandedSize || len(files) >= maxFiles {
			return nil, errors.New("hotpatch archive exceeds extraction limits")
		}
		body, err := io.ReadAll(tarball)
		if err != nil {
			return nil, err
		}
		if err := validateResource(name, body); err != nil {
			return nil, fmt.Errorf("invalid hotpatch resource %q: %w", name, err)
		}
		files[name] = body
		seenNames[strings.ToLower(name)] = true
		seenComponents[component] = true
		total += header.Size
	}
	padding, err := io.ReadAll(expanded)
	if err != nil {
		return nil, err
	}
	if expanded.N == 0 || compressed.Len() != 0 || len(bytes.Trim(padding, "\x00")) != 0 {
		return nil, errors.New("invalid trailing data in hotpatch archive")
	}
	for _, component := range components {
		if !seenComponents[component] {
			return nil, fmt.Errorf("hotpatch component %q has no resources", component)
		}
	}
	if allowedComponents["frontend"] && files["frontend/index.html"] == nil {
		return nil, errors.New("hotpatch frontend/index.html is required")
	}
	if allowedComponents["providers"] && files["providers/providers.json"] == nil {
		return nil, errors.New("hotpatch providers/providers.json is required")
	}
	return files, nil
}

func componentForPath(name string) string {
	switch name {
	case "providers/providers.json", "providers/model-hints.json":
		return "providers"
	case rendererPath, sidebarPath, predictionPath:
		return "injection"
	case "compat/compat-rules.json":
		return "compat"
	}
	dir, filename, ok := strings.Cut(name, "/")
	if !ok || dir != "frontend" || len(filename) > 255 ||
		!filenamePattern.MatchString(filename) || strings.Contains(filename, "..") {
		return ""
	}
	stem, _, _ := strings.Cut(strings.ToUpper(filename), ".")
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return ""
	}
	switch path.Ext(filename) {
	case ".html", ".css", ".js":
		return "frontend"
	default:
		return ""
	}
}

func validateResource(name string, data []byte) error {
	if !utf8.Valid(data) {
		return errors.New("resource must be valid UTF-8")
	}
	switch name {
	case "providers/providers.json":
		var providers struct {
			Presets []json.RawMessage `json:"presets"`
		}
		if json.Unmarshal(data, &providers) != nil || len(providers.Presets) == 0 {
			return errors.New("providers requires a nonempty presets array")
		}
	case "providers/model-hints.json":
		var hints []json.RawMessage
		if json.Unmarshal(data, &hints) != nil || hints == nil {
			return errors.New("model hints must be a JSON array")
		}
	case "compat/compat-rules.json":
		var rules map[string]json.RawMessage
		if json.Unmarshal(data, &rules) != nil || rules == nil {
			return errors.New("compatibility rules must be a JSON object")
		}
	case rendererPath:
		return injection.ValidateTranslationRenderer(data)
	case sidebarPath:
		return injection.ValidateSidebarMenuRenderer(data)
	case predictionPath:
		return injection.ValidatePredictionRenderer(data)
	case "frontend/index.html":
		document := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff")))
		document = strings.TrimSpace(strings.TrimPrefix(document, "<!doctype html>"))
		if !strings.HasPrefix(document, "<html") || len(document) <= len("<html") ||
			!strings.ContainsRune("> \t\r\n\f", rune(document[len("<html")])) ||
			!strings.HasSuffix(document, "</html>") || strings.ContainsRune(document, 0) {
			return errors.New("frontend index must be an HTML document")
		}
	}
	return nil
}
