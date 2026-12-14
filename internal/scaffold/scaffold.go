// Package scaffold generates lint-clean Go project blueprints.
package scaffold

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/benoitpetit/gorail/internal/initcmd"
	"github.com/benoitpetit/gorail/skills"
)

// Kinds lists the supported blueprints.
var Kinds = []string{"cli", "lib", "service", "workspace"}

// Report is the scaffold result.
type Report struct {
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`
	Module string   `json:"module"`
	Dir    string   `json:"dir"`
	Files  []string `json:"files"`
}

// Options control a run.
type Options struct {
	Kind, Name, Module, Parent string
}

var nameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

func goMinor() string {
	out, err := exec.CommandContext(context.Background(), "go", "env", "GOVERSION").Output()
	if err != nil {
		return "1.22"
	}
	p := strings.Split(strings.TrimPrefix(strings.TrimSpace(string(out)), "go"), ".")
	if len(p) < 2 {
		return "1.22"
	}
	return p[0] + "." + p[1]
}

// Run writes the blueprint into Parent/Name. It refuses to touch a non-empty directory.
func Run(o Options) (*Report, error) {
	valid := false
	for _, k := range Kinds {
		valid = valid || k == o.Kind
	}
	if !valid {
		return nil, fmt.Errorf("unknown kind %q (use one of %s)", o.Kind, strings.Join(Kinds, ", "))
	}
	if !nameRe.MatchString(o.Name) {
		return nil, fmt.Errorf("invalid project name %q", o.Name)
	}
	mod := o.Module
	if mod == "" {
		mod = o.Name
	}
	dir := filepath.Join(o.Parent, o.Name)
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return nil, fmt.Errorf("%s exists and is not empty", dir)
	}
	pkg := strings.ReplaceAll(strings.ToLower(o.Name), "-", "")
	v := strings.NewReplacer("{{MODULE}}", mod, "{{NAME}}", o.Name, "{{PKG}}", pkg, "{{GO}}", goMinor())

	files := blueprint(o.Kind)
	rep := &Report{Kind: o.Kind, Name: o.Name, Module: mod, Dir: dir}
	type blueprintFile struct{ rel, body string }
	blueprintFiles := make([]blueprintFile, 0, len(files))
	for key, body := range files {
		blueprintFiles = append(blueprintFiles, blueprintFile{v.Replace(key), v.Replace(body)})
	}
	slices.SortFunc(blueprintFiles, func(a, b blueprintFile) int { return strings.Compare(a.rel, b.rel) })
	for _, f := range blueprintFiles {
		if err := initcmd.WriteFile(filepath.Join(dir, filepath.FromSlash(f.rel)), []byte(f.body)); err != nil {
			return nil, err
		}
		rep.Files = append(rep.Files, f.rel)
	}
	for _, a := range []struct{ src, dst string }{
		{"assets/golangci.yml", ".golangci.yml"},
		{"assets/justfile", "justfile"},
		{"assets/gitignore", ".gitignore"},
		{"assets/ci.yml", ".github/workflows/ci.yml"},
	} {
		data, err := fs.ReadFile(skills.FS, skills.Root+"/"+a.src)
		if err != nil {
			return nil, fmt.Errorf("embedded asset %s: %w", a.src, err)
		}
		if err := initcmd.WriteFile(filepath.Join(dir, a.dst), []byte(v.Replace(string(data)))); err != nil {
			return nil, err
		}
		rep.Files = append(rep.Files, a.dst)
	}
	if err := initcmd.WriteFile(filepath.Join(dir, ".gorail", "project.json"), []byte("{\n  \"version\": 1,\n  \"kind\": \""+o.Kind+"\",\n  \"waivers\": []\n}\n")); err != nil {
		return nil, err
	}
	rep.Files = append(rep.Files, ".gorail/project.json")
	return rep, nil
}

func blueprint(kind string) map[string]string {
	switch kind {
	case "lib":
		return map[string]string{
			"go.mod":          "module {{MODULE}}\n\ngo {{GO}}\n",
			"{{PKG}}.go":      libSrc,
			"{{PKG}}_test.go": libTest,
			"README.md":       "# {{NAME}}\n\nGo library scaffolded by gorail.\n",
		}
	case "service":
		return map[string]string{
			"go.mod":                         "module {{MODULE}}\n\ngo {{GO}}\n",
			"cmd/{{NAME}}/main.go":           serviceMain,
			"internal/server/server.go":      serverSrc,
			"internal/server/server_test.go": serverTest,
			"README.md":                      "# {{NAME}}\n\nHTTP service scaffolded by gorail (stdlib net/http, slog, graceful shutdown).\n",
		}
	case "workspace":
		return map[string]string{
			"go.work":         "go {{GO}}\n\nuse (\n\t./app\n\t./lib\n)\n",
			"app/go.mod":      "module {{MODULE}}/app\n\ngo {{GO}}\n\nrequire {{MODULE}}/lib v0.0.0\n\nreplace {{MODULE}}/lib => ../lib\n",
			"app/main.go":     workspaceApp,
			"lib/go.mod":      "module {{MODULE}}/lib\n\ngo {{GO}}\n",
			"lib/lib.go":      "// Package lib is the shared workspace library.\npackage lib\n\n// Greeting returns the greeting for name.\nfunc Greeting(name string) string { return \"hello, \" + name }\n",
			"lib/lib_test.go": "package lib\n\nimport \"testing\"\n\nfunc TestGreeting(t *testing.T) {\n\tif got := Greeting(\"go\"); got != \"hello, go\" {\n\t\tt.Fatalf(\"got %q\", got)\n\t}\n}\n",
			"README.md":       "# {{NAME}}\n\nGo workspace scaffolded by gorail (`app` + `lib`).\n",
		}
	default:
		return map[string]string{
			"go.mod":                   "module {{MODULE}}\n\ngo {{GO}}\n",
			"cmd/{{NAME}}/main.go":     cliMain,
			"internal/app/app.go":      cliApp,
			"internal/app/app_test.go": cliTest,
			"README.md":                "# {{NAME}}\n\nCLI scaffolded by gorail.\n",
		}
	}
}
