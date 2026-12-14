package scaffold

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/benoitpetit/gorail/skills"
)

func TestScaffoldFileOrderDeterministic(t *testing.T) {
	dir := t.TempDir()
	rep, err := Run(Options{Kind: "lib", Name: "demo", Parent: dir})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"README.md", "demo.go", "demo_test.go", "go.mod",
		".golangci.yml", "justfile", ".gitignore", ".github/workflows/ci.yml", ".gorail/project.json"}
	if !slices.Equal(rep.Files, want) {
		t.Fatalf("want %v\ngot  %v", want, rep.Files)
	}
}

// TestGeneratedCIPinsMatchRepoCI keeps the generated-project CI template
// from drifting behind this repo's own workflow pins.
func TestGeneratedCIPinsMatchRepoCI(t *testing.T) {
	asset, err := fs.ReadFile(skills.FS, skills.Root+"/assets/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	repo, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	pins := map[string]*regexp.Regexp{
		"checkout":      regexp.MustCompile(`actions/checkout@v(\d+)`),
		"setup-go":      regexp.MustCompile(`actions/setup-go@v(\d+)`),
		"golangci-lint": regexp.MustCompile(`golangci-lint@v([0-9.]+)`),
	}
	for name, re := range pins {
		a := re.FindSubmatch(asset)
		r := re.FindSubmatch(repo)
		if a == nil || r == nil {
			t.Fatalf("%s pin not found (asset %v, repo %v)", name, a != nil, r != nil)
		}
		if !bytes.Equal(a[1], r[1]) {
			t.Errorf("%s pin drift: generated asset v%s != repo CI v%s", name, a[1], r[1])
		}
	}
}

func TestKindsCreateExpectedTrees(t *testing.T) {
	for _, kind := range Kinds {
		dir := t.TempDir()
		rep, err := Run(Options{Kind: kind, Name: "demo", Parent: dir})
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		common := []string{".golangci.yml", "justfile", ".gitignore", ".gorail/project.json"}
		if kind == "workspace" {
			common = append(common, "go.work") // pas de go.mod racine : go.work + modules app/lib
		} else {
			common = append(common, "go.mod")
		}
		for _, f := range common {
			if _, err := os.Stat(filepath.Join(rep.Dir, f)); err != nil {
				t.Errorf("%s: missing %s", kind, f)
			}
		}
	}
}

func TestGeneratedProjectsBuild(t *testing.T) {
	for _, kind := range []string{"cli", "lib", "service"} {
		dir := t.TempDir()
		rep, err := Run(Options{Kind: kind, Name: "demo", Parent: dir, Module: "github.com/benoitpetit/demo"})
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(context.Background(), "go", "test", "./...")
		cmd.Dir = rep.Dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", kind, err, b)
		}
	}
	dir := t.TempDir()
	rep, err := Run(Options{Kind: "workspace", Name: "demo", Parent: dir})
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"app", "lib"} {
		cmd := exec.CommandContext(context.Background(), "go", "test", "./...")
		cmd.Dir = filepath.Join(rep.Dir, sub)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("workspace/%s: %v\n%s", sub, err, b)
		}
	}
}

func TestWorkspaceAppHasPackageComment(t *testing.T) {
	dir := t.TempDir()
	rep, err := Run(Options{Kind: "workspace", Name: "demo", Parent: dir})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(rep.Dir, "app", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if trimmed := strings.TrimSpace(string(data)); !strings.HasPrefix(trimmed, "// Package main") {
		t.Errorf("workspace app/main.go needs a package comment for revive, got:\n%s", data)
	}
}

func TestGeneratedCIHandlesWorkspaces(t *testing.T) {
	dir := t.TempDir()
	rep, err := Run(Options{Kind: "workspace", Name: "demo", Parent: dir})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(rep.Dir, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "for dir in $modules") {
		t.Errorf("generated CI must loop over modules so it works at a go.work root:\n%s", data)
	}
}

func TestScaffoldRefusesBadInput(t *testing.T) {
	dir := t.TempDir()
	if _, err := Run(Options{Kind: "nope", Name: "x", Parent: dir}); err == nil {
		t.Fatal("want unknown-kind error")
	}
	if _, err := Run(Options{Kind: "cli", Name: "../x", Parent: dir}); err == nil {
		t.Fatal("want invalid-name error")
	}
	if err := os.MkdirAll(filepath.Join(dir, "full"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "full", "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(Options{Kind: "cli", Name: "full", Parent: dir}); err == nil {
		t.Fatal("want non-empty-dir error")
	}
}

func TestServiceTemplateHardening(t *testing.T) {
	dir := t.TempDir()
	rep, err := Run(Options{Kind: "service", Name: "demo", Parent: dir})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct{ file, needle string }{
		{"cmd/demo/main.go", "ReadTimeout"},
		{"cmd/demo/main.go", "WriteTimeout"},
		{"cmd/demo/main.go", "IdleTimeout"},
		{"cmd/demo/main.go", "MaxHeaderBytes"},
		{"cmd/demo/main.go", "SIGTERM"},
		{"cmd/demo/main.go", "BaseContext"},
		{"internal/server/server.go", "/readyz"},
		{"internal/server/server.go", "MaxBytesReader"},
		{"internal/server/server.go", "recover()"},
	} {
		b, readErr := os.ReadFile(filepath.Join(rep.Dir, want.file))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !strings.Contains(string(b), want.needle) {
			t.Errorf("%s must contain %q", want.file, want.needle)
		}
	}
}

func TestTemplateModuleAwareness(t *testing.T) {
	dir := t.TempDir()
	rep, err := Run(Options{Kind: "cli", Name: "demo", Parent: dir, Module: "github.com/benoitpetit/demo"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := os.ReadFile(filepath.Join(rep.Dir, ".golangci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg), "github.com/benoitpetit/demo") {
		t.Errorf("goimports local-prefixes must be the module path, got:\n%s", cfg)
	}
	app, err := os.ReadFile(filepath.Join(rep.Dir, "internal", "app", "app.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(app), "flag.NewFlagSet") {
		t.Errorf("the CLI template must show flag parsing, got:\n%s", app)
	}
}
