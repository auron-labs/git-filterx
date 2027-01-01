package preflight

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const markerName = "git-filterx-unfinished"

// WriteMarker records inside gitDir that a run has started and not finished.
// info says where the backup is, so the refusal and restore can point at it.
func WriteMarker(gitDir, info string) error {
	if err := os.WriteFile(filepath.Join(gitDir, markerName), []byte(info), 0o600); err != nil {
		return fmt.Errorf("write unfinished-run marker: %w", err)
	}
	return nil
}

// ReadMarker returns the marker's content, or "" when no run is unfinished.
func ReadMarker(gitDir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(gitDir, markerName)) //nolint:gosec // fixed name inside the git directory
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read unfinished-run marker: %w", err)
	}
	if len(b) == 0 {
		return "unfinished", nil
	}
	return string(b), nil
}

// ClearMarker removes the marker after a run finishes or is restored.
func ClearMarker(gitDir string) error {
	if err := os.Remove(filepath.Join(gitDir, markerName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove unfinished-run marker: %w", err)
	}
	return nil
}
