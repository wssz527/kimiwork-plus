package injection

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
)

// The injection assets are versioned JavaScript payloads. They are executed by
// the page, not by Go, and this package deliberately does not rewrite them: the
// renderer speaks a fixed protocol with the CDP host
// (__kwgTranslation / __kwgTranslate / __kwgTranslationReceive /
// __kwgTranslationConfig / __kwgTranslationGeneration) and any edit here is a
// protocol change, not a tweak.
//
//go:embed translation-renderer.v1.js sidebar-menu.v1.js prompt-prediction.v1.js
var assets embed.FS

// Asset is one versioned payload.
type Asset struct {
	// Name is the file name inside this package.
	Name string `json:"name"`
	// Version is the protocol generation the payload speaks.
	Version int `json:"version"`
	// SHA256 is the digest of the exact bytes that are injected.
	SHA256 string `json:"sha256"`
	// Bytes is the payload size, for the panel's diagnostics.
	Bytes int `json:"bytes"`
}

// ErrAssetMissing means the embedded payload is not what this build expects.
var ErrAssetMissing = errors.New("injection_asset_missing")

// ErrContractMismatch means the payload does not declare the host protocol.
var ErrContractMismatch = errors.New("injection_contract_mismatch")

const (
	rendererFile       = "translation-renderer.v1.js"
	rendererVersion    = 1
	sidebarMenuFile    = "sidebar-menu.v1.js"
	sidebarMenuVersion = 1
	predictionFile     = "prompt-prediction.v1.js"
	predictionVersion  = 1
)

// requiredMarkers are the globals the payload must define for the CDP host to
// speak to it. `__kwgTranslationScope` is not listed: the host writes that
// preamble itself, before the payload, so the payload never names it.
var requiredMarkers = []string{
	"__kwgTranslation",
	"__kwgTranslate",
	"__kwgTranslationReceive",
	"__kwgTranslationConfig",
	"__kwgTranslationGeneration",
}

var sidebarRequiredMarkers = []string{
	"__kwgSidebarMenu",
	"__kwgSidebarAction",
	"__kwgSidebarReceive",
	"__kwgSidebarGeneration",
}

var predictionRequiredMarkers = []string{
	"__kwgPrediction", "__kwgPredictionAction", "__kwgPredictionGeneration",
	"status", "deliver", "retirePrevious",
}

func compileMarkerPatterns(markers []string) []*regexp.Regexp {
	patterns := make([]*regexp.Regexp, 0, len(markers))
	for _, marker := range markers {
		patterns = append(patterns, regexp.MustCompile(`(?:^|[^\pL\pN_$])`+marker+`(?:$|[^\pL\pN_$])`))
	}
	return patterns
}

var (
	markerPatterns           = compileMarkerPatterns(requiredMarkers)
	sidebarMarkerPatterns    = compileMarkerPatterns(sidebarRequiredMarkers)
	predictionMarkerPatterns = compileMarkerPatterns(predictionRequiredMarkers)
)

var rendererOverride struct {
	sync.RWMutex
	read func() ([]byte, bool)
}

var sidebarMenuOverride struct {
	sync.RWMutex
	read func() ([]byte, bool)
}

var predictionOverride struct {
	sync.RWMutex
	read func() ([]byte, bool)
}

func SetPredictionRendererOverride(read func() ([]byte, bool)) {
	predictionOverride.Lock()
	predictionOverride.read = read
	predictionOverride.Unlock()
}

func SetTranslationRendererOverride(read func() ([]byte, bool)) {
	rendererOverride.Lock()
	rendererOverride.read = read
	rendererOverride.Unlock()
}

func SetSidebarMenuRendererOverride(read func() ([]byte, bool)) {
	sidebarMenuOverride.Lock()
	sidebarMenuOverride.read = read
	sidebarMenuOverride.Unlock()
}

func validateMarkers(data []byte, markers []string, patterns []*regexp.Regexp) error {
	for i, pattern := range patterns {
		if !pattern.Match(data) {
			return fmt.Errorf("%w: %s", ErrContractMismatch, markers[i])
		}
	}
	return nil
}

func ValidateTranslationRenderer(data []byte) error {
	return validateMarkers(data, requiredMarkers, markerPatterns)
}

func ValidateSidebarMenuRenderer(data []byte) error {
	return validateMarkers(data, sidebarRequiredMarkers, sidebarMarkerPatterns)
}

// TranslationRenderer returns the active payload bytes and their descriptor.
func TranslationRenderer() ([]byte, Asset, error) {
	rendererOverride.RLock()
	read := rendererOverride.read
	rendererOverride.RUnlock()
	if read != nil {
		if data, ok := read(); ok && ValidateTranslationRenderer(data) == nil {
			return data, describeAsset(rendererFile, rendererVersion, data), nil
		}
	}
	data, err := assets.ReadFile(rendererFile)
	if err != nil {
		return nil, Asset{}, fmt.Errorf("%w: %s", ErrAssetMissing, rendererFile)
	}
	if err := ValidateTranslationRenderer(data); err != nil {
		return nil, Asset{}, err
	}
	return data, describeAsset(rendererFile, rendererVersion, data), nil
}

// SidebarMenuRenderer returns the active sidebar context-menu payload bytes and their descriptor.
func SidebarMenuRenderer() ([]byte, Asset, error) {
	sidebarMenuOverride.RLock()
	read := sidebarMenuOverride.read
	sidebarMenuOverride.RUnlock()
	if read != nil {
		if data, ok := read(); ok && ValidateSidebarMenuRenderer(data) == nil {
			return data, describeAsset(sidebarMenuFile, sidebarMenuVersion, data), nil
		}
	}
	data, err := assets.ReadFile(sidebarMenuFile)
	if err != nil {
		return nil, Asset{}, fmt.Errorf("%w: %s", ErrAssetMissing, sidebarMenuFile)
	}
	if err := ValidateSidebarMenuRenderer(data); err != nil {
		return nil, Asset{}, err
	}
	return data, describeAsset(sidebarMenuFile, sidebarMenuVersion, data), nil
}

func ValidatePredictionRenderer(data []byte) error {
	return validateMarkers(data, predictionRequiredMarkers, predictionMarkerPatterns)
}

// PredictionRenderer returns the Work-only prompt prediction payload.
func PredictionRenderer() ([]byte, Asset, error) {
	predictionOverride.RLock()
	read := predictionOverride.read
	predictionOverride.RUnlock()
	if read != nil {
		if data, ok := read(); ok && ValidatePredictionRenderer(data) == nil {
			return data, describeAsset(predictionFile, predictionVersion, data), nil
		}
	}
	data, err := assets.ReadFile(predictionFile)
	if err != nil {
		return nil, Asset{}, fmt.Errorf("%w: %s", ErrAssetMissing, predictionFile)
	}
	if err := ValidatePredictionRenderer(data); err != nil {
		return nil, Asset{}, err
	}
	return data, describeAsset(predictionFile, predictionVersion, data), nil
}

func describeAsset(name string, version int, data []byte) Asset {
	digest := sha256.Sum256(data)
	return Asset{Name: name, Version: version,
		SHA256: hex.EncodeToString(digest[:]), Bytes: len(data)}
}

// Describe lists active payload descriptors without returning their bytes.
func Describe() ([]Asset, error) {
	_, translationAsset, err := TranslationRenderer()
	if err != nil {
		return nil, err
	}
	_, sidebarAsset, err := SidebarMenuRenderer()
	if err != nil {
		return nil, err
	}
	_, predictionAsset, err := PredictionRenderer()
	if err != nil {
		return nil, err
	}
	out := []Asset{translationAsset, sidebarAsset, predictionAsset}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
