package resolve

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// TemplateCandidates lists template filenames searched when --template is omitted.
var TemplateCandidates = []string{
	".env.example",
	".env.sample",
	".env.template",
	".env.dist",
}

// TargetCandidates lists local target filenames searched when --target is omitted.
var TargetCandidates = []string{
	".env",
	".env.local",
}

// Options configures template and target path resolution.
type Options struct {
	Dir      string
	Template string
	Target   string
}

// Paths holds the resolved template and target file locations.
type Paths struct {
	Template     string
	Target       string
	TargetExists bool
}

// Resolve determines the template and target paths without guessing ambiguously.
func Resolve(opts Options) (Paths, error) {
	dir := opts.Dir
	if dir == "" {
		dir = "."
	}

	templatePath, err := resolveTemplate(dir, opts.Template)
	if err != nil {
		return Paths{}, err
	}

	targetPath, targetExists, err := resolveTarget(dir, opts.Target)
	if err != nil {
		return Paths{}, err
	}

	same, err := SamePath(templatePath, targetPath)
	if err != nil {
		return Paths{}, err
	}
	if same {
		return Paths{}, fmt.Errorf("template and target refer to the same file: %s", templatePath)
	}

	return Paths{
		Template:     templatePath,
		Target:       targetPath,
		TargetExists: targetExists,
	}, nil
}

func resolveTemplate(dir, explicit string) (string, error) {
	if explicit != "" {
		p := joinIfRelative(dir, explicit)
		info, err := os.Stat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("template file not found: %s", p)
			}
			return "", fmt.Errorf("stat template %s: %w", p, err)
		}
		if info.IsDir() {
			return "", fmt.Errorf("template path is a directory: %s", p)
		}
		return p, nil
	}

	var found []string
	for _, name := range TemplateCandidates {
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if err == nil && !info.IsDir() {
			found = append(found, p)
		}
	}

	switch len(found) {
	case 0:
		return "", fmt.Errorf(
			"no template file found in %s (checked %s); specify --template <path>",
			dir,
			strings.Join(TemplateCandidates, ", "),
		)
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf(
			"multiple template files found (%s); specify --template <path> to choose one",
			strings.Join(found, ", "),
		)
	}
}

func resolveTarget(dir, explicit string) (string, bool, error) {
	if explicit != "" {
		p := joinIfRelative(dir, explicit)
		info, err := os.Stat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return p, false, nil
			}
			return "", false, fmt.Errorf("stat target %s: %w", p, err)
		}
		if info.IsDir() {
			return "", false, fmt.Errorf("target path is a directory: %s", p)
		}
		return p, true, nil
	}

	var found []string
	for _, name := range TargetCandidates {
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if err == nil && !info.IsDir() {
			found = append(found, p)
		}
	}

	switch len(found) {
	case 0:
		return filepath.Join(dir, ".env"), false, nil
	case 1:
		return found[0], true, nil
	default:
		return "", false, fmt.Errorf(
			"multiple target env files found (%s); specify --target <path> to choose one",
			strings.Join(found, ", "),
		)
	}
}

func joinIfRelative(dir, path string) string {
	if filepath.IsAbs(path) || dir == "." || dir == "" {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

// SamePath reports whether two paths refer to the same file (accounting for symlinks and relative paths).
func SamePath(a, b string) (bool, error) {
	absA, err := filepath.Abs(a)
	if err != nil {
		return false, err
	}
	absB, err := filepath.Abs(b)
	if err != nil {
		return false, err
	}
	if absA == absB {
		return true, nil
	}
	infoA, errA := os.Stat(absA)
	infoB, errB := os.Stat(absB)
	if errA == nil && errB == nil {
		return os.SameFile(infoA, infoB), nil
	}
	return false, nil
}
