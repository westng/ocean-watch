package runtimeupdate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// FileIssue identifies a bundle-relative file without exposing local paths or raw I/O errors.
type FileIssue struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type fileFailures []FileIssue

func (failures fileFailures) Error() string {
	return fmt.Sprintf("Ocean Watch runtime file %s: %s", failures[0].Path, failures[0].Reason)
}

const runtimeManifestPath = ".codex-plugin/runtime-manifest.json"
const pluginManifestPath = ".codex-plugin/plugin.json"

func readFailure(path string, err error) fileFailures {
	reason := "unreadable"
	if errors.Is(err, os.ErrNotExist) {
		reason = "missing"
	}
	return fileFailures{{Path: path, Reason: reason}}
}

func verifyBundleFile(root, path, expected string) ([]byte, fileFailures) {
	// Manifest entries must also be safe to display on a different platform.
	if !safeResourcePath(path) || strings.ContainsAny(path, ":\\") || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return nil, fileFailures{{Path: runtimeManifestPath, Reason: "invalid_path"}}
	}
	if !validSHA256(strings.TrimSpace(expected)) {
		return nil, fileFailures{{Path: path, Reason: "invalid_manifest_hash"}}
	}
	payload, err := readRegularFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		return nil, readFailure(path, err)
	}
	if !matchesHash(payload, expected) {
		return nil, fileFailures{{Path: path, Reason: "hash_mismatch"}}
	}
	return payload, nil
}
