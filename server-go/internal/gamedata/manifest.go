// Package gamedata loads static XML tables and exported gamedata bundles into an immutable RAM catalog.
package gamedata

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// VerifyManifest parses <dataDir>/gamedata/manifest.sha256 and verifies every listed file's SHA256 digest.
func VerifyManifest(dataDir string) (map[string]string, error) {
	manifestPath := filepath.Join(dataDir, "gamedata", "manifest.sha256")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}

	hashes := make(map[string]string)
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("manifest line %d malformed", i+1)
		}
		expectedHex := strings.ToLower(strings.TrimSpace(parts[0]))
		relPath := parts[1]
		if len(expectedHex) != 64 {
			return nil, fmt.Errorf("manifest line %d invalid sha256 length", i+1)
		}
		if err := validateRelPath(relPath); err != nil {
			return nil, fmt.Errorf("manifest line %d invalid path %q: %w", i+1, relPath, err)
		}
		if _, dup := hashes[relPath]; dup {
			return nil, fmt.Errorf("manifest duplicate entry %q", relPath)
		}

		fullPath := filepath.Join(dataDir, filepath.FromSlash(relPath))
		actualHex, err := sha256File(fullPath)
		if err != nil {
			return nil, fmt.Errorf("hash %q: %w", relPath, err)
		}
		if actualHex != expectedHex {
			return nil, fmt.Errorf("sha256 mismatch for %q: got %s, want %s", relPath, actualHex, expectedHex)
		}
		hashes[relPath] = actualHex
	}

	if len(hashes) == 0 {
		return nil, errors.New("manifest is empty")
	}
	return hashes, nil
}

func validateRelPath(rel string) error {
	if rel == "" {
		return errors.New("empty path")
	}
	if strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") {
		return errors.New("path must be relative with forward slashes")
	}
	cleaned := filepath.ToSlash(filepath.Clean(rel))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return errors.New("path escapes data directory")
	}
	return nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
