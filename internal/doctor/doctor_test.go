package doctor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateCaches(t *testing.T) {
	t.Helper()
	t.Setenv("GOCACHE", t.TempDir())
	t.Setenv("GOMODCACHE", t.TempDir())
}

func TestDoctorToolInstallHints(t *testing.T) {
	for _, tool := range toolList {
		if !tool.Required && tool.InstallHint == "" {
			t.Errorf("optional tool %q has no installation hint", tool.Name)
		}
	}
}

func TestDoctorAirInstallCommand(t *testing.T) {
	for _, tool := range toolList {
		if tool.Name != "air" {
			continue
		}
		if !strings.HasPrefix(tool.InstallHint, "go install github.com/air-verse/air@") {
			t.Fatalf("air hint should be a go install command, got %q", tool.InstallHint)
		}
		return
	}
	t.Fatal("air is not listed")
}

func TestDoctorInstallHintJSON(t *testing.T) {
	withHint, err := json.Marshal(Tool{Name: "gotestsum", InstallHint: "go install gotest.tools/gotestsum@latest"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(withHint), `"install_hint":"go install gotest.tools/gotestsum@latest"`) {
		t.Fatalf("JSON is missing install_hint: %s", withHint)
	}

	withoutHint, err := json.Marshal(Tool{Name: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(withoutHint), "install_hint") {
		t.Fatalf("empty install_hint should be omitted: %s", withoutHint)
	}
}

func TestDoctorOmitsHintForFoundTool(t *testing.T) {
	isolateCaches(t)
	bin := t.TempDir()
	for _, name := range []string{"go", "gotestsum"} {
		path := filepath.Join(bin, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)

	rep := Run(t.TempDir())
	for _, tool := range rep.Tools {
		if tool.Name == "gotestsum" {
			if !tool.Found {
				t.Fatal("stub gotestsum should be found")
			}
			if tool.InstallHint != "" {
				t.Fatalf("found tool should not carry installation guidance: %+v", tool)
			}
			return
		}
	}
	t.Fatal("gotestsum is not listed")
}

func TestDoctorProjectAndIssues(t *testing.T) {
	isolateCaches(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := Run(dir)
	if !rep.Project["go.mod"] || rep.Project[".golangci.yml"] {
		t.Fatalf("unexpected project map: %+v", rep.Project)
	}
	var noLint bool
	for _, i := range rep.Issues {
		if i.Code == "NO_GOLANGCI_CONFIG" && !i.Blocking {
			noLint = true
		}
	}
	if !noLint {
		t.Fatalf("want a non-blocking NO_GOLANGCI_CONFIG, got %+v", rep.Issues)
	}
}

func TestDoctorVendorConflict(t *testing.T) {
	isolateCaches(t)
	t.Setenv("GOFLAGS", "-mod=vendor")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := Run(dir)
	if rep.ExitCode != 2 {
		t.Fatalf("want blocking vendor conflict, got %+v", rep.Issues)
	}
}

func TestDoctorNoGoMod(t *testing.T) {
	isolateCaches(t)
	rep := Run(t.TempDir())
	if len(rep.Issues) == 0 || rep.ExitCode != 0 {
		t.Fatalf("NO_GO_MOD is non-blocking, got exit %d: %+v", rep.ExitCode, rep.Issues)
	}
}

func TestVersionLess(t *testing.T) {
	cases := []struct {
		have, want string
		less       bool
	}{
		{"go1.21.0", "1.22", true},
		{"go1.22.1", "1.22", false},
		{"go1.23", "1.22", false},
	}
	for _, c := range cases {
		if got := versionLess(c.have, c.want); got != c.less {
			t.Errorf("versionLess(%q, %q) = %v, want %v", c.have, c.want, got, c.less)
		}
	}
}

func TestDoctorRaceWithoutCGO(t *testing.T) {
	isolateCaches(t)
	t.Setenv("GOFLAGS", "-race")
	t.Setenv("CGO_ENABLED", "0")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := Run(dir)
	if rep.ExitCode != 2 {
		t.Fatalf("want a blocking race/cgo conflict, got %+v", rep.Issues)
	}
	found := false
	for _, i := range rep.Issues {
		if i.Code == "RACE_WITHOUT_CGO" && i.Blocking {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing RACE_WITHOUT_CGO: %+v", rep.Issues)
	}
}

func TestDoctorToolchainTooOld(t *testing.T) {
	isolateCaches(t)
	t.Setenv("GOTOOLCHAIN", "local")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 99.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := Run(dir)
	found := false
	for _, i := range rep.Issues {
		if i.Code == "TOOLCHAIN_TOO_OLD" && i.Blocking {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing TOOLCHAIN_TOO_OLD: %+v", rep.Issues)
	}
}

// stubDoctorTools puts a fake binary for every known tool on PATH.
// The named tool ("" for none) exits 1 silently, like a broken shim.
func stubDoctorTools(t *testing.T, broken string) {
	t.Helper()
	bin := t.TempDir()
	for _, tool := range toolList {
		body := "#!/bin/sh\necho \"" + tool.Name + " version 1.0.0\"\n"
		switch tool.Name {
		case broken:
			body = "#!/bin/sh\nexit 1\n"
		case "go":
			body = "#!/bin/sh\ncase \"$1\" in\nversion) echo \"go version go1.24.0\" ;;\nenv) echo \"\" ;;\nesac\n"
		}
		if err := os.WriteFile(filepath.Join(bin, tool.Name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

func TestDoctorToolNotRunnable(t *testing.T) {
	stubDoctorTools(t, "govulncheck")
	rep := Run(t.TempDir())
	found := false
	for _, i := range rep.Issues {
		if i.Code == "TOOL_NOT_RUNNABLE" && strings.Contains(i.Message, "govulncheck") {
			found = true
		}
	}
	if !found {
		t.Fatalf("want TOOL_NOT_RUNNABLE for broken govulncheck stub, got %+v", rep.Issues)
	}
	for _, tool := range rep.Tools {
		if tool.Name == "govulncheck" && (!tool.Found || tool.Version != "") {
			t.Fatalf("broken tool must be Found with empty Version, got %+v", tool)
		}
	}
}

func TestDoctorBrokenGoTool(t *testing.T) {
	stubDoctorTools(t, "go")
	rep := Run(t.TempDir())
	found := false
	for _, i := range rep.Issues {
		if i.Code == "TOOL_NOT_RUNNABLE" && strings.Contains(i.Message, "go found on PATH") {
			found = true
		}
	}
	if !found {
		t.Fatalf("want TOOL_NOT_RUNNABLE for broken go, got %+v", rep.Issues)
	}
	for _, tool := range rep.Tools {
		if tool.Name == "go" && (!tool.Found || tool.Runnable) {
			t.Fatalf("broken go must be Found but not Runnable, got %+v", tool)
		}
	}
}

func TestDoctorConfigAtWorkspaceRoot(t *testing.T) {
	isolateCaches(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.work"), []byte("go 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(dir, ".gorail")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "project.json"), []byte("{not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := Run(dir)
	found := false
	for _, i := range rep.Issues {
		if i.Code == "INVALID_PROJECT_CONFIG" && strings.Contains(i.Message, "cannot parse") {
			found = true
		}
	}
	if !found {
		t.Fatalf("want INVALID_PROJECT_CONFIG at workspace root, got %+v", rep.Issues)
	}
}

func TestDoctorConfigReadError(t *testing.T) {
	isolateCaches(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// project.json as a directory: exists, but cannot be read as a file.
	if err := os.MkdirAll(filepath.Join(dir, ".gorail", "project.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	rep := Run(dir)
	found := false
	for _, i := range rep.Issues {
		if i.Code == "INVALID_PROJECT_CONFIG" && strings.Contains(i.Message, "cannot read") {
			found = true
		}
	}
	if !found {
		t.Fatalf("want INVALID_PROJECT_CONFIG cannot-read, got %+v", rep.Issues)
	}
}

func TestDoctorInvalidProjectConfig(t *testing.T) {
	cases := []struct{ name, config, want string }{
		{"malformed", "{not json\n", "cannot parse"},
		{"waiver-no-reason", "{\"waivers\":[{\"rule\":\"PROD_PANIC\"}]}\n", "reason is required"},
		{"protected-override", "{\"rules\":{\"TLS_INSECURE\":\"off\"}}\n", "protected"},
		{"waiver-unknown-rule", "{\"waivers\":[{\"rule\":\"PROD_PANCS\",\"reason\":\"typo\"}]}\n", "unknown rule"},
		{"severity-bogus", "{\"rules\":{\"PROD_PANIC\":\"blocking\"}}\n", "invalid severity"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateCaches(t)
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.24\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cfgDir := filepath.Join(dir, ".gorail")
			if err := os.MkdirAll(cfgDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(cfgDir, "project.json"), []byte(tc.config), 0o644); err != nil {
				t.Fatal(err)
			}
			rep := Run(dir)
			found := false
			for _, i := range rep.Issues {
				if i.Code == "INVALID_PROJECT_CONFIG" && strings.Contains(i.Message, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("want INVALID_PROJECT_CONFIG containing %q, got %+v", tc.want, rep.Issues)
			}
			if rep.ExitCode != 0 {
				t.Fatalf("config warnings must not block doctor, exit=%d", rep.ExitCode)
			}
		})
	}
}
