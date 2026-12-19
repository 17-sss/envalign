package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadResolvesMultiTargetsAndMergesDefaults(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "apps/web/.env.example"), "NEXT_PUBLIC_URL=http://localhost:3000\n")
	writeFile(t, filepath.Join(root, "apps/web/.env.local"), "NEXT_PUBLIC_URL=http://127.0.0.1:3000\n")
	writeFile(t, filepath.Join(root, "apps/api/.env.template"), "PORT=8080\n")
	writeFile(t, filepath.Join(root, "apps/worker/.env.sample"), "QUEUE=default\n")

	cfgPath := filepath.Join(root, DefaultFileName)
	writeFile(t, cfgPath, `{
  "$schema": "https://example.invalid/envalign.schema.json",
  "strict": true,
  "backup": true,
  "targets": [
    {
      "name": "web",
      "template": "apps/web/.env.example",
      "target": "apps/web/.env.local"
    },
    {
      "name": "api",
      "dir": "apps/api",
      "strict": false,
      "disallowEmpty": true
    },
    {
      "dir": "apps/worker",
      "prune": true,
      "backup": false
    }
  ]
}
`)

	foundPath, found, err := Discover(root)
	if err != nil || !found || foundPath != cfgPath {
		t.Fatalf("Discover got (%q, %v, %v), want (%q, true, nil)", foundPath, found, err, cfgPath)
	}

	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if len(loaded.Targets) != 3 {
		t.Fatalf("got %d targets, want 3", len(loaded.Targets))
	}

	web := loaded.Targets[0]
	if web.Name != "web" || !web.Paths.TargetExists || !web.Strict || !web.Backup || web.DisallowEmpty || web.Prune {
		t.Fatalf("unexpected web target: %+v", web)
	}

	api := loaded.Targets[1]
	if api.Name != "api" || api.Paths.TargetExists || api.Strict || !api.DisallowEmpty || !api.Backup {
		t.Fatalf("unexpected api target: %+v", api)
	}
	if api.Paths.Template != filepath.Join(root, "apps/api/.env.template") {
		t.Fatalf("unexpected api template path: %q", api.Paths.Template)
	}
	if api.Paths.Target != filepath.Join(root, "apps/api/.env") {
		t.Fatalf("unexpected api target path: %q", api.Paths.Target)
	}

	worker := loaded.Targets[2]
	if worker.Name != "" || !worker.Strict || !worker.Prune || worker.Backup {
		t.Fatalf("unexpected worker target: %+v", worker)
	}
}

func TestLoadRejectsInvalidConfigsAndDuplicateTargets(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a/.env.example"), "A=1\n")
	writeFile(t, filepath.Join(root, "b/.env.example"), "B=1\n")

	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name:    "unknown field",
			content: `{"strictMode": true, "targets": [{"dir": "a"}]}`,
			wantErr: "unknown field",
		},
		{
			name:    "empty targets",
			content: `{"targets": []}`,
			wantErr: "at least one entry",
		},
		{
			name:    "trailing json garbage",
			content: `{"targets": [{"dir": "a"}]} {"extra": 1}`,
			wantErr: "trailing content",
		},
		{
			name:    "duplicate target name",
			content: `{"targets": [{"name": "svc", "dir": "a"}, {"name": "svc", "dir": "b"}]}`,
			wantErr: `duplicate target name "svc"`,
		},
		{
			name:    "duplicate resolved target file",
			content: `{"targets": [{"template": "a/.env.example", "target": "shared.env"}, {"template": "b/.env.example", "target": "./shared.env"}]}`,
			wantErr: "same target file",
		},
		{
			name:    "cross target template collision",
			content: `{"targets": [{"template": "a/.env.example", "target": "b/.env.example"}, {"template": "b/.env.example", "target": "b/.env"}]}`,
			wantErr: "collides with",
		},
		{
			name:    "backup collides with another target",
			content: `{"targets": [{"template": "a/.env.example", "target": "app.env", "backup": true}, {"template": "b/.env.example", "target": "app.env.bak"}]}`,
			wantErr: "backup collides",
		},
		{
			name:    "backup collides with template",
			content: `{"targets": [{"template": "a/.env.example", "target": "app.env", "backup": true}, {"template": "app.env.bak", "target": "b/.env"}]}`,
			wantErr: "backup collides",
		},
		{
			name:    "explicit empty target path",
			content: `{"targets": [{"template": "a/.env.example", "target": ""}]}`,
			wantErr: "must not be empty",
		},
		{
			name:    "explicit whitespace target path",
			content: `{"targets": [{"template": "a/.env.example", "target": "   "}]}`,
			wantErr: "must not be empty",
		},
		{
			name:    "explicit null target path",
			content: `{"targets": [{"template": "a/.env.example", "target": null}]}`,
			wantErr: "not null",
		},
		{
			name:    "explicit empty template path",
			content: `{"targets": [{"template": ""}]}`,
			wantErr: "must not be empty",
		},
		{
			name:    "explicit null dir path",
			content: `{"targets": [{"dir": null}]}`,
			wantErr: "not null",
		},
		{
			name:    "null single target entry",
			content: `{"prune": true, "targets": [null]}`,
			wantErr: "must be an object, not null",
		},
		{
			name:    "null entry in multi target array",
			content: `{"targets": [{"dir": "a"}, null]}`,
			wantErr: "must be an object, not null",
		},
	}

	writeFile(t, filepath.Join(root, "app.env.bak"), "X=1\n")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(root, strings.ReplaceAll(tc.name, " ", "-")+".json")
			writeFile(t, p, tc.content)
			_, err := Load(p)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Load error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadRejectsSymlinkedDirectoryAliasForNonExistentTarget(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "apps/api/.env.example"), "A=1\n")
	if err := os.Symlink(filepath.Join(root, "apps/api"), filepath.Join(root, "api-link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	cfgPath := filepath.Join(root, DefaultFileName)
	writeFile(t, cfgPath, `{"targets": [{"dir": "apps/api"}, {"dir": "api-link"}]}`)

	if _, err := Load(cfgPath); err == nil || !strings.Contains(err.Error(), "same target file") {
		t.Fatalf("expected symlink-directory duplicate target error, got: %v", err)
	}
}

func TestDiscoverReturnsFalseWhenAbsent(t *testing.T) {
	dir := t.TempDir()
	path, found, err := Discover(dir)
	if err != nil || found || path != "" {
		t.Fatalf("Discover got (%q, %v, %v), want (\"\", false, nil)", path, found, err)
	}
}

func TestDiscoverAndLoadRejectDanglingConfigSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, DefaultFileName)
	if err := os.Symlink(filepath.Join(dir, "missing-shared.json"), link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	if _, found, err := Discover(dir); err == nil || found || !strings.Contains(err.Error(), "cannot be resolved") {
		t.Fatalf("expected dangling symlink error from Discover, got found=%v err=%v", found, err)
	}
	if _, err := Load(link); err == nil || !strings.Contains(err.Error(), "cannot be resolved") {
		t.Fatalf("expected dangling symlink error from Load, got err=%v", err)
	}
}

func TestConfigRejectsDirectoryQualifiedFilePaths(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, ".envalign.json")
	writeFile(t, cfgFile, `{"targets": [{"dir": "."}]}`)

	for _, bad := range []string{cfgFile + "/", cfgFile + "/.", dir + "/."} {
		if _, err := ResolvePath(dir, bad); err == nil || !strings.Contains(err.Error(), "refers to a directory") {
			t.Fatalf("ResolvePath(%q): expected directory-qualified rejection, got %v", bad, err)
		}
		if _, err := Load(bad); err == nil || !strings.Contains(err.Error(), "refers to a directory") {
			t.Fatalf("Load(%q): expected directory-qualified rejection, got %v", bad, err)
		}
	}
}
