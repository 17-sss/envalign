package resolve

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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

// PathItem represents one target's input and output file paths for conflict validation.
type PathItem struct {
	Label    string
	Template string
	Target   string
	Backup   string
}

// Resolve determines the template and target paths without guessing ambiguously.
func Resolve(opts Options) (Paths, error) {
	dir := opts.Dir
	if dir == "" {
		dir = "."
	}
	if hasParentTraversal(dir) {
		resolvedDir, err := ResolvePath("", dir)
		if err != nil {
			return Paths{}, err
		}
		dir = resolvedDir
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

// CheckPathConflicts ensures read-only inputs (templates, config) and write destinations
// (targets, backups) never collide within or across target jobs.
func CheckPathConflicts(items []PathItem, configPath string) error {
	for i, a := range items {
		labelA := itemLabel(i, a.Label)
		if same, err := SamePath(a.Template, a.Target); err != nil {
			return err
		} else if same {
			return fmt.Errorf("%s: template and target refer to the same file: %s", labelA, a.Target)
		}

		if configPath != "" {
			if same, err := SamePath(a.Target, configPath); err != nil {
				return err
			} else if same {
				return fmt.Errorf("%s: target collides with config file: %s", labelA, configPath)
			}
		}

		if a.Backup != "" {
			if same, err := SamePath(a.Backup, a.Template); err != nil {
				return err
			} else if same {
				return fmt.Errorf("%s: backup path %s collides with template %s", labelA, a.Backup, a.Template)
			}
			if same, err := SamePath(a.Backup, a.Target); err != nil {
				return err
			} else if same {
				return fmt.Errorf("%s: backup path %s collides with target %s", labelA, a.Backup, a.Target)
			}
			if configPath != "" {
				if same, err := SamePath(a.Backup, configPath); err != nil {
					return err
				} else if same {
					return fmt.Errorf("%s: backup path %s collides with config file %s", labelA, a.Backup, configPath)
				}
			}
		}

		for j := i + 1; j < len(items); j++ {
			b := items[j]
			labelB := itemLabel(j, b.Label)

			if same, err := SamePath(a.Target, b.Target); err != nil {
				return err
			} else if same {
				return fmt.Errorf("%s and %s resolve to the same target file: %s", labelA, labelB, b.Target)
			}
			if same, err := SamePath(a.Target, b.Template); err != nil {
				return err
			} else if same {
				return fmt.Errorf("%s target collides with %s template: %s", labelA, labelB, a.Target)
			}
			if same, err := SamePath(a.Template, b.Target); err != nil {
				return err
			} else if same {
				return fmt.Errorf("%s target collides with %s template: %s", labelB, labelA, b.Target)
			}

			if a.Backup != "" {
				if same, err := SamePath(a.Backup, b.Target); err != nil {
					return err
				} else if same {
					return fmt.Errorf("%s backup collides with %s target: %s", labelA, labelB, a.Backup)
				}
				if same, err := SamePath(a.Backup, b.Template); err != nil {
					return err
				} else if same {
					return fmt.Errorf("%s backup collides with %s template: %s", labelA, labelB, a.Backup)
				}
				if b.Backup != "" {
					if same, err := SamePath(a.Backup, b.Backup); err != nil {
						return err
					} else if same {
						return fmt.Errorf("%s and %s resolve to the same backup file: %s", labelA, labelB, a.Backup)
					}
				}
			}
			if b.Backup != "" {
				if same, err := SamePath(b.Backup, a.Target); err != nil {
					return err
				} else if same {
					return fmt.Errorf("%s backup collides with %s target: %s", labelB, labelA, b.Backup)
				}
				if same, err := SamePath(b.Backup, a.Template); err != nil {
					return err
				} else if same {
					return fmt.Errorf("%s backup collides with %s template: %s", labelB, labelA, b.Backup)
				}
			}
		}
	}
	return nil
}

func itemLabel(index int, label string) string {
	if label != "" {
		return label
	}
	return fmt.Sprintf("target #%d", index+1)
}

func resolveTemplate(dir, explicit string) (string, error) {
	if explicit != "" {
		if err := ValidateFilePath(explicit); err != nil {
			return "", fmt.Errorf("template path %w", err)
		}
		p, err := ResolvePath(dir, explicit)
		if err != nil {
			return "", err
		}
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
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("template path is not a regular file: %s", p)
		}
		return p, nil
	}

	type templateCandidate struct {
		path       string
		nonRegular bool
	}
	var found []templateCandidate
	for _, name := range TemplateCandidates {
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", fmt.Errorf("stat template candidate %s: %w", p, err)
		}
		if info.IsDir() {
			continue
		}
		found = append(found, templateCandidate{
			path:       p,
			nonRegular: !info.Mode().IsRegular(),
		})
	}

	switch len(found) {
	case 0:
		return "", fmt.Errorf(
			"no template file found in %s (checked %s); specify --template <path>",
			dir,
			strings.Join(TemplateCandidates, ", "),
		)
	case 1:
		if found[0].nonRegular {
			return "", fmt.Errorf("template path is not a regular file: %s", found[0].path)
		}
		return found[0].path, nil
	default:
		names := make([]string, len(found))
		for i, c := range found {
			names[i] = c.path
		}
		return "", fmt.Errorf(
			"multiple template files found (%s); specify --template <path> to choose one",
			strings.Join(names, ", "),
		)
	}
}

func resolveTarget(dir, explicit string) (string, bool, error) {
	if explicit != "" {
		if err := ValidateFilePath(explicit); err != nil {
			return "", false, fmt.Errorf("target path %w", err)
		}
		p, err := ResolvePath(dir, explicit)
		if err != nil {
			return "", false, err
		}
		info, err := os.Lstat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if err := ensureParentDirExists(p); err != nil {
					return "", false, err
				}
				return p, false, nil
			}
			return "", false, fmt.Errorf("stat target %s: %w", p, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", false, fmt.Errorf("target path %s is a symlink; refusing to overwrite symlinks (pass the resolved file path directly)", p)
		}
		if info.IsDir() {
			return "", false, fmt.Errorf("target path is a directory: %s", p)
		}
		if !info.Mode().IsRegular() {
			return "", false, fmt.Errorf("target path is not a regular file: %s", p)
		}
		return p, true, nil
	}

	type targetCandidate struct {
		path       string
		isSymlink  bool
		nonRegular bool
	}
	var found []targetCandidate
	for _, name := range TargetCandidates {
		p := filepath.Join(dir, name)
		info, err := os.Lstat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", false, fmt.Errorf("stat target candidate %s: %w", p, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			found = append(found, targetCandidate{path: p, isSymlink: true})
			continue
		}
		if info.IsDir() {
			continue
		}
		found = append(found, targetCandidate{
			path:       p,
			nonRegular: !info.Mode().IsRegular(),
		})
	}

	switch len(found) {
	case 0:
		p := filepath.Join(dir, ".env")
		if info, err := os.Lstat(p); err == nil {
			if info.IsDir() {
				return "", false, fmt.Errorf("target path is a directory: %s", p)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return "", false, fmt.Errorf("target path %s is a symlink; refusing to overwrite symlinks (pass the resolved file path directly)", p)
			}
			if !info.Mode().IsRegular() {
				return "", false, fmt.Errorf("target path is not a regular file: %s", p)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", false, fmt.Errorf("stat target %s: %w", p, err)
		}
		if err := ensureParentDirExists(p); err != nil {
			return "", false, err
		}
		return p, false, nil
	case 1:
		if found[0].isSymlink {
			return "", false, fmt.Errorf("target path %s is a symlink; refusing to overwrite symlinks (pass the resolved file path directly)", found[0].path)
		}
		if found[0].nonRegular {
			return "", false, fmt.Errorf("target path is not a regular file: %s", found[0].path)
		}
		return found[0].path, true, nil
	default:
		names := make([]string, len(found))
		for i, c := range found {
			names[i] = c.path
		}
		return "", false, fmt.Errorf(
			"multiple target env files found (%s); specify --target <path> to choose one",
			strings.Join(names, ", "),
		)
	}
}

func ensureParentDirExists(targetPath string) error {
	parent := filepath.Dir(targetPath)
	info, err := os.Stat(parent)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("target parent directory does not exist: %s (for target %s)", parent, targetPath)
		}
		return fmt.Errorf("stat target parent directory %s: %w", parent, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("target parent path is not a directory: %s (for target %s)", parent, targetPath)
	}
	return nil
}

// ValidateFilePath rejects directory-qualified file paths (trailing slash/backslash
// or terminal "." / ".." component) before path cleaning can turn them into regular filenames.
func ValidateFilePath(raw string) error {
	if raw == "" {
		return nil
	}
	if strings.HasSuffix(raw, "/") || strings.HasSuffix(raw, string(os.PathSeparator)) {
		return fmt.Errorf("%q refers to a directory, not a file", raw)
	}
	lastSep := strings.LastIndexAny(raw, "/"+string(os.PathSeparator))
	lastSeg := raw[lastSep+1:]
	if lastSeg == "." || lastSeg == ".." {
		return fmt.Errorf("%q refers to a directory, not a file", raw)
	}
	return nil
}

// ResolvePath combines base and raw without allowing lexical cleaning to
// collapse ".." segments across symlink components.
func ResolvePath(base, raw string) (string, error) {
	if !hasParentTraversal(base) && !hasParentTraversal(raw) {
		return joinIfRelative(base, raw), nil
	}
	return resolveTraversalPath(base, raw)
}

func joinIfRelative(dir, path string) string {
	if filepath.IsAbs(path) || dir == "." || dir == "" {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

func hasParentTraversal(p string) bool {
	for _, seg := range splitPathSegments(p) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func splitPathSegments(p string) []string {
	return strings.FieldsFunc(p, func(r rune) bool {
		return r == '/' || r == os.PathSeparator
	})
}

func resolveTraversalPath(base, raw string) (string, error) {
	var cur string
	var rest string
	if raw == "" {
		raw = base
		base = ""
	}

	if filepath.IsAbs(raw) {
		vol := filepath.VolumeName(raw)
		cur = vol + string(os.PathSeparator)
		rest = raw[len(vol):]
	} else {
		if base == "" || base == "." {
			wd, err := os.Getwd()
			if err != nil {
				return "", err
			}
			cur = wd
		} else if hasParentTraversal(base) {
			resolvedBase, err := resolveTraversalPath("", base)
			if err != nil {
				return "", err
			}
			cur = resolvedBase
		} else {
			absBase, err := filepath.Abs(base)
			if err != nil {
				return "", err
			}
			cur = absBase
		}
		rest = raw
	}

	for _, seg := range splitPathSegments(rest) {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			if _, err := os.Lstat(cur); err != nil {
				return "", fmt.Errorf("cannot traverse '..' through %s: %w", cur, err)
			}
			resolved, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", fmt.Errorf("cannot traverse '..' through %s: %w", cur, err)
			}
			resolvedInfo, err := os.Stat(resolved)
			if err != nil {
				return "", fmt.Errorf("cannot traverse '..' through %s: %w", cur, err)
			}
			if !resolvedInfo.IsDir() {
				return "", fmt.Errorf("cannot traverse '..' through non-directory %s", cur)
			}
			cur = filepath.Dir(resolved)
			continue
		}
		cur = filepath.Join(cur, seg)
	}

	return filepath.Clean(cur), nil
}

// SamePath reports whether two paths refer to the same file, accounting for symlinks,
// symlinked ancestor directories of non-existent files, hard links, and relative paths.
func SamePath(a, b string) (bool, error) {
	canonA, err := canonicalizePath(a)
	if err != nil {
		return false, err
	}
	canonB, err := canonicalizePath(b)
	if err != nil {
		return false, err
	}
	if canonA == canonB {
		return true, nil
	}
	if (runtime.GOOS == "windows" || runtime.GOOS == "darwin") && strings.EqualFold(canonA, canonB) {
		return true, nil
	}
	infoA, errA := os.Stat(canonA)
	infoB, errB := os.Stat(canonB)
	if errA == nil && errB == nil {
		return os.SameFile(infoA, infoB), nil
	}
	return false, nil
}

func canonicalizePath(p string) (string, error) {
	if hasParentTraversal(p) {
		resolved, err := resolveTraversalPath("", p)
		if err != nil {
			return "", err
		}
		p = resolved
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	cur := abs
	var tail []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			resolved, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				parent := filepath.Dir(cur)
				if parent == cur {
					resolved = cur
				} else if pRes, pErr := filepath.EvalSymlinks(parent); pErr == nil {
					resolved = filepath.Join(pRes, filepath.Base(cur))
				} else {
					resolved = cur
				}
			}
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}
