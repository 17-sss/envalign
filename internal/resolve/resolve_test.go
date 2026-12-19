package resolve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func touch(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("KEY=val\n"), 0o600); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

func TestResolveAutoDetectsSingleTemplateAndTarget(t *testing.T) {
	dir := t.TempDir()
	tpl := touch(t, dir, ".env.sample")
	tgt := touch(t, dir, ".env.local")

	paths, err := Resolve(Options{Dir: dir})
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if paths.Template != tpl || paths.Target != tgt || !paths.TargetExists {
		t.Fatalf("unexpected resolved paths: %+v", paths)
	}
}

func TestResolveDefaultsTargetToDotEnvWhenAbsent(t *testing.T) {
	dir := t.TempDir()
	tpl := touch(t, dir, ".env.example")

	paths, err := Resolve(Options{Dir: dir})
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if paths.Template != tpl {
		t.Fatalf("template=%q, want %q", paths.Template, tpl)
	}
	if paths.Target != filepath.Join(dir, ".env") {
		t.Fatalf("target=%q, want %q", paths.Target, filepath.Join(dir, ".env"))
	}
	if paths.TargetExists {
		t.Fatal("expected TargetExists=false")
	}
}

func TestResolveRejectsAmbiguousTemplates(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, ".env.example")
	touch(t, dir, ".env.template")

	_, err := Resolve(Options{Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "multiple template files") {
		t.Fatalf("expected ambiguous template error, got: %v", err)
	}
}

func TestResolveRejectsAmbiguousTargets(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, ".env.example")
	touch(t, dir, ".env")
	touch(t, dir, ".env.local")

	_, err := Resolve(Options{Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "multiple target env files") {
		t.Fatalf("expected ambiguous target error, got: %v", err)
	}
}

func TestResolveExplicitPathsOverrideAmbiguity(t *testing.T) {
	dir := t.TempDir()
	tpl := touch(t, dir, ".env.template")
	touch(t, dir, ".env.example")
	touch(t, dir, ".env")
	tgt := touch(t, dir, ".env.local")

	paths, err := Resolve(Options{
		Dir:      dir,
		Template: ".env.template",
		Target:   ".env.local",
	})
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if paths.Template != tpl || paths.Target != tgt || !paths.TargetExists {
		t.Fatalf("unexpected paths: %+v", paths)
	}
}

func TestResolveRejectsSameFile(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, ".env.example")

	_, err := Resolve(Options{
		Dir:      dir,
		Template: ".env.example",
		Target:   ".env.example",
	})
	if err == nil || !strings.Contains(err.Error(), "same file") {
		t.Fatalf("expected same-file error, got: %v", err)
	}
}

func TestResolveRejectsSymlinkTargetValidAndBroken(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, ".env.example")
	external := touch(t, dir, "managed.env")

	// Valid symlink auto-detected as .env must be refused.
	linkPath := filepath.Join(dir, ".env")
	if err := os.Symlink(external, linkPath); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := Resolve(Options{Dir: dir}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink refusal for valid link, got: %v", err)
	}

	// Broken symlink passed explicitly must also be refused (not treated as missing).
	broken := filepath.Join(dir, ".env.broken")
	if err := os.Symlink(filepath.Join(dir, "does-not-exist"), broken); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(Options{Dir: dir, Target: ".env.broken"}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink refusal for broken link, got: %v", err)
	}
}

func TestSamePathDetectsSymlinkedAncestorOfNonExistentFiles(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "apps", "api")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	aliasDir := filepath.Join(root, "api-link")
	if err := os.Symlink(realDir, aliasDir); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	same, err := SamePath(filepath.Join(realDir, ".env"), filepath.Join(aliasDir, ".env"))
	if err != nil {
		t.Fatalf("SamePath failed: %v", err)
	}
	if !same {
		t.Fatal("expected SamePath=true for non-existent files under symlinked ancestor directory")
	}
}

func TestCheckPathConflictsRejectsCrossTargetAndBackupCollisions(t *testing.T) {
	dir := t.TempDir()
	items := []PathItem{
		{
			Label:    `target #1 ("a")`,
			Template: filepath.Join(dir, ".env.example"),
			Target:   filepath.Join(dir, ".env"),
			Backup:   filepath.Join(dir, ".env.bak"),
		},
		{
			Label:    `target #2 ("b")`,
			Template: filepath.Join(dir, ".env.other"),
			Target:   filepath.Join(dir, ".env.bak"),
		},
	}
	if err := CheckPathConflicts(items, ""); err == nil || !strings.Contains(err.Error(), "backup collides") {
		t.Fatalf("expected backup collision error, got: %v", err)
	}

	crossItems := []PathItem{
		{
			Label:    "target #1",
			Template: filepath.Join(dir, ".env.example"),
			Target:   filepath.Join(dir, ".env"),
		},
		{
			Label:    "target #2",
			Template: filepath.Join(dir, ".env"),
			Target:   filepath.Join(dir, ".env.local"),
		},
	}
	if err := CheckPathConflicts(crossItems, ""); err == nil || !strings.Contains(err.Error(), "collides with") {
		t.Fatalf("expected cross-target template collision error, got: %v", err)
	}
}

func TestResolveRejectsMissingTargetParentDirectory(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, ".env.example")

	if _, err := Resolve(Options{
		Dir:      dir,
		Template: ".env.example",
		Target:   "missing/.env",
	}); err == nil || !strings.Contains(err.Error(), "parent directory does not exist") {
		t.Fatalf("expected missing parent directory error, got: %v", err)
	}
}

func TestResolveAutoDetectRejectsDotEnvDirectory(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, ".env.example")
	if err := os.Mkdir(filepath.Join(dir, ".env"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := Resolve(Options{Dir: dir}); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("expected directory target error, got: %v", err)
	}
}

func TestResolvePathFollowsSymlinkBeforeParentTraversal(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "work")
	otherDir := filepath.Join(root, "other")
	otherChild := filepath.Join(otherDir, "child")
	for _, d := range []string{workDir, otherChild} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	touch(t, workDir, ".env.example")
	touch(t, workDir, ".env")
	realTarget := touch(t, otherDir, ".env")

	linkPath := filepath.Join(workDir, "link")
	if err := os.Symlink(otherChild, linkPath); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	paths, err := Resolve(Options{
		Dir:      workDir,
		Template: ".env.example",
		Target:   "link/../.env",
	})
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	sameReal, err := SamePath(paths.Target, realTarget)
	if err != nil || !sameReal {
		t.Fatalf("expected target %q to resolve to %q (same=%v err=%v)", paths.Target, realTarget, sameReal, err)
	}
	sameLocal, err := SamePath(paths.Target, filepath.Join(workDir, ".env"))
	if err != nil || sameLocal {
		t.Fatalf("target %q must not collapse lexically to workDir/.env", paths.Target)
	}

	// Traversing ".." through a regular file must fail.
	if _, err := ResolvePath(workDir, ".env/../.env.example"); err == nil || !strings.Contains(err.Error(), "non-directory") {
		t.Fatalf("expected non-directory traversal error, got: %v", err)
	}
}

func TestResolveRejectsDirectoryQualifiedFilePaths(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, ".env.example")
	touch(t, dir, "review-example")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{
		"review-example/",
		"review-example/.",
		"sub/../review-example/",
		"sub/../review-example/.",
		".",
		"..",
	} {
		if _, err := Resolve(Options{Dir: dir, Template: ".env.example", Target: bad}); err == nil || !strings.Contains(err.Error(), "refers to a directory") {
			t.Fatalf("target %q: expected directory-qualified rejection, got %v", bad, err)
		}
		if _, err := Resolve(Options{Dir: dir, Template: bad, Target: ".env"}); err == nil || !strings.Contains(err.Error(), "refers to a directory") {
			t.Fatalf("template %q: expected directory-qualified rejection, got %v", bad, err)
		}
	}
}
