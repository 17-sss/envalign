package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/17-sss/envalign/internal/resolve"
)

// DefaultFileName is the configuration file auto-detected in the working directory.
const DefaultFileName = ".envalign.json"

// File represents the on-disk JSON schema for .envalign.json.
type File struct {
	Schema        string    `json:"$schema,omitempty"`
	Strict        *bool     `json:"strict,omitempty"`
	DisallowEmpty *bool     `json:"disallowEmpty,omitempty"`
	Prune         *bool     `json:"prune,omitempty"`
	Backup        *bool     `json:"backup,omitempty"`
	Targets       []*Target `json:"targets"`
}

// OptionalPath distinguishes an omitted JSON path field from an explicitly empty or null one.
type OptionalPath struct {
	set   bool
	value string
}

// UnmarshalJSON rejects null, empty, and whitespace-only path values.
func (p *OptionalPath) UnmarshalJSON(data []byte) error {
	p.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		return errors.New("path must be a non-empty string, not null")
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return err
	}
	if strings.TrimSpace(s) == "" {
		return errors.New("path must not be empty")
	}
	p.value = s
	return nil
}

// Target configures a single template-to-target env pair inside .envalign.json.
type Target struct {
	Name          string       `json:"name,omitempty"`
	Dir           OptionalPath `json:"dir,omitempty"`
	Template      OptionalPath `json:"template,omitempty"`
	Target        OptionalPath `json:"target,omitempty"`
	Strict        *bool        `json:"strict,omitempty"`
	DisallowEmpty *bool        `json:"disallowEmpty,omitempty"`
	Prune         *bool        `json:"prune,omitempty"`
	Backup        *bool        `json:"backup,omitempty"`
}

// ResolvedTarget holds resolved paths and merged default options for one config entry.
type ResolvedTarget struct {
	Name          string
	Paths         resolve.Paths
	RawDir        string
	RawTemplate   string
	RawTarget     string
	Strict        bool
	DisallowEmpty bool
	Prune         bool
	Backup        bool
}

// Loaded holds the resolved targets parsed from a configuration file.
type Loaded struct {
	Path    string
	Raw     string
	Targets []ResolvedTarget
}

// Discover checks whether DefaultFileName exists in dir.
// A dangling symlink at DefaultFileName returns an error instead of falling back to auto-discovery.
func Discover(dir string) (string, bool, error) {
	if dir == "" {
		dir = "."
	}
	resolvedDir, err := resolve.ResolvePath("", dir)
	if err != nil {
		return "", false, err
	}
	p := filepath.Join(resolvedDir, DefaultFileName)
	linfo, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("stat config %s: %w", p, err)
	}
	info := linfo
	if linfo.Mode()&os.ModeSymlink != 0 {
		info, err = os.Stat(p)
		if err != nil {
			return "", false, fmt.Errorf("config symlink %s cannot be resolved: %w", p, err)
		}
	}
	if info.IsDir() {
		return "", false, fmt.Errorf("config path is a directory: %s", p)
	}
	if !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("config path is not a regular file: %s", p)
	}
	return p, true, nil
}

// ResolvePath resolves an explicit config path against dir without collapsing
// ".." segments across symlinks.
func ResolvePath(dir, explicit string) (string, error) {
	if err := resolve.ValidateFilePath(explicit); err != nil {
		return "", fmt.Errorf("config path %w", err)
	}
	return resolve.ResolvePath(dir, explicit)
}

// Load reads, validates, and resolves all targets declared in configPath.
func Load(configPath string) (*Loaded, error) {
	if err := resolve.ValidateFilePath(configPath); err != nil {
		return nil, fmt.Errorf("config path %w", err)
	}
	resolvedConfigPath, err := resolve.ResolvePath("", configPath)
	if err != nil {
		return nil, err
	}
	configPath = resolvedConfigPath

	linfo, err := os.Lstat(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("config file not found: %s", configPath)
		}
		return nil, fmt.Errorf("stat config %s: %w", configPath, err)
	}
	info := linfo
	if linfo.Mode()&os.ModeSymlink != 0 {
		info, err = os.Stat(configPath)
		if err != nil {
			return nil, fmt.Errorf("config symlink %s cannot be resolved: %w", configPath, err)
		}
	}
	if info.IsDir() {
		return nil, fmt.Errorf("config path is a directory: %s", configPath)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("config path is not a regular file: %s", configPath)
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", configPath, err)
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var raw File
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", configPath, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("parse config %s: unexpected trailing content after JSON object", configPath)
	}
	if len(raw.Targets) == 0 {
		return nil, fmt.Errorf("config %s must define at least one entry in \"targets\"", configPath)
	}

	configDir := filepath.Dir(configPath)
	seenNames := make(map[string]int)
	resolved := make([]ResolvedTarget, 0, len(raw.Targets))
	pathItems := make([]resolve.PathItem, 0, len(raw.Targets))

	for i, entry := range raw.Targets {
		if entry == nil {
			return nil, fmt.Errorf("config %s: target #%d must be an object, not null", configPath, i+1)
		}
		name := strings.TrimSpace(entry.Name)
		label := formatEntryLabel(i, name)
		if name != "" {
			if prev, dup := seenNames[name]; dup {
				return nil, fmt.Errorf("config %s: duplicate target name %q (targets #%d and #%d)", configPath, name, prev+1, i+1)
			}
			seenNames[name] = i
		}

		entryDir := configDir
		if entry.Dir.set {
			var err error
			entryDir, err = resolve.ResolvePath(configDir, entry.Dir.value)
			if err != nil {
				return nil, fmt.Errorf("config %s %s: %w", configPath, label, err)
			}
		}

		paths, err := resolve.Resolve(resolve.Options{
			Dir:      entryDir,
			Template: entry.Template.value,
			Target:   entry.Target.value,
		})
		if err != nil {
			return nil, fmt.Errorf("config %s %s: %w", configPath, label, err)
		}

		backup := boolOr(entry.Backup, raw.Backup)
		backupPath := ""
		if backup {
			backupPath = paths.Target + ".bak"
		}

		resolved = append(resolved, ResolvedTarget{
			Name:          name,
			Paths:         paths,
			RawDir:        entry.Dir.value,
			RawTemplate:   entry.Template.value,
			RawTarget:     entry.Target.value,
			Strict:        boolOr(entry.Strict, raw.Strict),
			DisallowEmpty: boolOr(entry.DisallowEmpty, raw.DisallowEmpty),
			Prune:         boolOr(entry.Prune, raw.Prune),
			Backup:        backup,
		})
		pathItems = append(pathItems, resolve.PathItem{
			Label:    label,
			Template: paths.Template,
			Target:   paths.Target,
			Backup:   backupPath,
		})
	}

	if err := resolve.CheckPathConflicts(pathItems, configPath); err != nil {
		return nil, fmt.Errorf("config %s: %w", configPath, err)
	}

	return &Loaded{
		Path:    configPath,
		Raw:     string(data),
		Targets: resolved,
	}, nil
}

func formatEntryLabel(index int, name string) string {
	if name != "" {
		return fmt.Sprintf("target #%d (%q)", index+1, name)
	}
	return fmt.Sprintf("target #%d", index+1)
}

func boolOr(primary, fallback *bool) bool {
	if primary != nil {
		return *primary
	}
	if fallback != nil {
		return *fallback
	}
	return false
}
