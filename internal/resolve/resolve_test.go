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
