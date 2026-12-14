package gate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func stubPATH(t *testing.T, scripts map[string]string) {
	t.Helper()
	bin := t.TempDir()
	for name, body := range scripts {
		p := filepath.Join(bin, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A module with no Go files now fails audit (no scannable files);
	// gate fixtures must be real modules.
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestGatePass(t *testing.T) {
	stubPATH(t, map[string]string{
		"go": `#!/bin/sh
if [ "$1" = env ]; then if [ "$2" = GOVERSION ]; then echo go1.23.0; else echo 1; fi; exit 0; fi
exit 0
`,
		"gofmt":         "#!/bin/sh\nexit 0\n",
		"goimports":     "#!/bin/sh\nexit 0\n",
		"golangci-lint": "#!/bin/sh\nexit 0\n",
		"govulncheck":   "#!/bin/sh\nexit 0\n",
	})
	rep := Run(Options{CWD: project(t)})
	if rep.Status != Pass || rep.ExitCode != 0 {
		t.Fatalf("want pass/0, got %s/%d: %+v", rep.Status, rep.ExitCode, rep)
	}
	for _, s := range rep.Steps {
		if s.Name == "test" && !strings.Contains(s.Command, "-count=1") {
			t.Fatalf("test step must bypass the result cache: %s", s.Command)
		}
	}
}

func TestGateFail(t *testing.T) {
	stubPATH(t, map[string]string{
		"go": `#!/bin/sh
if [ "$1" = env ]; then if [ "$2" = GOVERSION ]; then echo go1.23.0; else echo 1; fi; exit 0; fi
if [ "$1" = vet ]; then exit 1; fi
exit 0
`,
		"gofmt": "#!/bin/sh\nexit 0\n",
	})
	rep := Run(Options{CWD: project(t)})
	if rep.Status != Fail || rep.ExitCode != 2 {
		t.Fatalf("want fail/2, got %s/%d", rep.Status, rep.ExitCode)
	}
}

func TestGateDegraded(t *testing.T) {
	stubPATH(t, map[string]string{
		"go":    "#!/bin/sh\nif [ \"$1\" = env ]; then echo 1; fi\nexit 0\n",
		"gofmt": "#!/bin/sh\nexit 0\n",
	})
	rep := Run(Options{CWD: project(t)})
	if rep.Status != Degraded || rep.ExitCode != 2 {
		t.Fatalf("want degraded/2 by default, got %s/%d", rep.Status, rep.ExitCode)
	}
	if allowed := Run(Options{CWD: project(t), AllowDegraded: true}); allowed.ExitCode != 0 {
		t.Fatalf("--allow-degraded must exit 0, got %d", allowed.ExitCode)
	}
}

func TestGateRaceUnavailableIsDegraded(t *testing.T) {
	stubPATH(t, map[string]string{
		"go": `#!/bin/sh
if [ "$1" = env ]; then if [ "$2" = GOVERSION ]; then echo go1.23.0; else echo 0; fi; exit 0; fi
exit 0
`,
		"gofmt": `#!/bin/sh
exit 0
`,
	})
	rep := Run(Options{CWD: project(t)})
	for _, s := range rep.Steps {
		if s.Name == "test" {
			if s.Status != Degraded || !strings.Contains(s.Output, "race") {
				t.Fatalf("want a degraded test step naming the race detector, got %+v", s)
			}
			return
		}
	}
	t.Fatal("no test step")
}

func TestGateImportsUnformatted(t *testing.T) {
	stubPATH(t, map[string]string{
		"go": `#!/bin/sh
if [ "$1" = env ]; then if [ "$2" = GOVERSION ]; then echo go1.23.0; else echo 1; fi; exit 0; fi
exit 0
`,
		"gofmt":     "#!/bin/sh\nexit 0\n",
		"goimports": "#!/bin/sh\necho main.go\n",
	})
	rep := Run(Options{CWD: project(t)})
	if rep.Status != Fail || rep.ExitCode != 2 {
		t.Fatalf("want fail/2 for unformatted imports, got %s/%d", rep.Status, rep.ExitCode)
	}
	for _, s := range rep.Steps {
		if s.Name == "imports" && (s.Status != Fail || !strings.Contains(s.Output, "main.go")) {
			t.Fatalf("want the imports step to fail with the file list, got %+v", s)
		}
	}
}

func TestGateBuildsAndVerifiesModules(t *testing.T) {
	log := filepath.Join(t.TempDir(), "cmds")
	t.Setenv("CMDS", log)
	stubPATH(t, map[string]string{
		"go": `#!/bin/sh
if [ "$1" = env ]; then if [ "$2" = GOVERSION ]; then echo go1.23.0; else echo 1; fi; exit 0; fi
echo "$@" >> "$CMDS"
exit 0
`,
		"gofmt":     "#!/bin/sh\nexit 0\n",
		"goimports": "#!/bin/sh\nexit 0\n",
	})
	Run(Options{CWD: project(t)})
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"build ./...", "mod verify"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("gate must run `go %s`, got:\n%s", want, data)
		}
	}
}

func TestGateTimeout(t *testing.T) {
	stubPATH(t, map[string]string{
		"go": `#!/bin/sh
if [ "$1" = env ]; then if [ "$2" = GOVERSION ]; then echo go1.23.0; else echo 1; fi; exit 0; fi
if [ "$1" = test ]; then /bin/sleep 2; fi
exit 0
`,
		"gofmt": "#!/bin/sh\nexit 0\n",
	})
	rep := Run(Options{CWD: project(t), Timeout: 100 * time.Millisecond})
	var timedOut bool
	for _, s := range rep.Steps {
		if s.Name == "test" {
			timedOut = s.TimedOut && s.Status == Fail
		}
	}
	if !timedOut || rep.ExitCode != 2 {
		t.Fatalf("want a timed-out test step, got %+v", rep.Steps)
	}
}

func TestGateNoGoMod(t *testing.T) {
	if rep := Run(Options{CWD: t.TempDir()}); rep.ExitCode != 2 || rep.Status != Fail {
		t.Fatalf("want fail/2, got %s/%d", rep.Status, rep.ExitCode)
	}
}

func writeWorkspace(t *testing.T, modules ...string) string {
	t.Helper()
	root := t.TempDir()
	var b strings.Builder
	b.WriteString("go 1.23\n\nuse (\n")
	for _, m := range modules {
		fmt.Fprintf(&b, "	./%s\n", m)
	}
	b.WriteString(")\n")
	if err := os.WriteFile(filepath.Join(root, "go.work"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, m := range modules {
		dir := filepath.Join(root, m)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/"+m+"\n\ngo 1.23\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte("package "+m+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func stepNames(rep *Report) map[string]bool {
	names := make(map[string]bool, len(rep.Steps))
	for _, s := range rep.Steps {
		names[s.Name] = true
	}
	return names
}

func TestGateWorkspace(t *testing.T) {
	stubPATH(t, map[string]string{
		"go": `#!/bin/sh
if [ "$1" = env ]; then if [ "$2" = GOVERSION ]; then echo go1.23.0; else echo 1; fi; exit 0; fi
exit 0
`,
		"gofmt":         "#!/bin/sh\nexit 0\n",
		"goimports":     "#!/bin/sh\nexit 0\n",
		"golangci-lint": "#!/bin/sh\nexit 0\n",
		"govulncheck":   "#!/bin/sh\nexit 0\n",
	})
	root := writeWorkspace(t, "app", "lib")
	rep := Run(Options{CWD: root})
	if rep.Status != Pass || rep.ExitCode != 0 {
		t.Fatalf("want pass/0, got %s/%d", rep.Status, rep.ExitCode)
	}
	names := stepNames(rep)
	for _, want := range []string{"workspace", "app/audit", "app/test", "lib/audit", "lib/test"} {
		if !names[want] {
			t.Errorf("missing workspace step %q; got %v", want, names)
		}
	}
}

func TestWorkspaceModulesCommentsAndQuotes(t *testing.T) {
	root := writeWorkspace(t, "app", "lib")
	goWork := "go 1.23\n\nuse (\n\t./app // app\n\t\"./lib\" // lib\n)\n"
	if err := os.WriteFile(filepath.Join(root, "go.work"), []byte(goWork), 0o644); err != nil {
		t.Fatal(err)
	}
	modules, err := workspaceModules(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(modules) != 2 {
		t.Fatalf("want 2 modules, got %d: %v", len(modules), modules)
	}
	found := map[string]bool{}
	for _, module := range modules {
		found[filepath.Base(module)] = true
	}
	for _, want := range []string{"app", "lib"} {
		if !found[want] {
			t.Errorf("missing module %q in %v", want, modules)
		}
	}
}

func TestGateWorkspaceFailsOneModule(t *testing.T) {
	stubPATH(t, map[string]string{
		"go": `#!/bin/sh
if [ "$1" = env ]; then if [ "$2" = GOVERSION ]; then echo go1.23.0; else echo 1; fi; exit 0; fi
if [ "$1" = vet ] && [ -f FAIL_VET ]; then exit 1; fi
exit 0
`,
		"gofmt":         "#!/bin/sh\nexit 0\n",
		"goimports":     "#!/bin/sh\nexit 0\n",
		"golangci-lint": "#!/bin/sh\nexit 0\n",
		"govulncheck":   "#!/bin/sh\nexit 0\n",
	})
	root := writeWorkspace(t, "app", "lib")
	if err := os.WriteFile(filepath.Join(root, "app", "FAIL_VET"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := Run(Options{CWD: root})
	if rep.Status != Fail || rep.ExitCode != 2 {
		t.Fatalf("want fail/2, got %s/%d: %+v", rep.Status, rep.ExitCode, rep.Steps)
	}
	byName := make(map[string]Step, len(rep.Steps))
	for _, s := range rep.Steps {
		byName[s.Name] = s
	}
	if s := byName["app/vet"]; s.Status != Fail {
		t.Errorf("app/vet = %s, want fail", s.Status)
	}
	if s := byName["lib/vet"]; s.Status != Pass {
		t.Errorf("lib/vet = %s, want pass", s.Status)
	}
}

func TestGoMinorAtLeast(t *testing.T) {
	cases := map[string]bool{
		"go1.22.5":  false,
		"go1.23":    true,
		"go1.23.0":  true,
		"go1.24rc1": true,
		"garbage":   false,
	}
	for in, want := range cases {
		if got := goMinorAtLeast(in, 23); got != want {
			t.Errorf("goMinorAtLeast(%q, 23) = %v, want %v", in, got, want)
		}
	}
}

func TestTidyStepDegradesOnOldGo(t *testing.T) {
	stubPATH(t, map[string]string{
		"go": `#!/bin/sh
if [ "$1 $2" = "env GOVERSION" ]; then echo go1.22.5; exit 0; fi
if [ "$1" = mod ] && [ "$2" = tidy ]; then echo "unexpected failure"; exit 1; fi
exit 0
`,
	})
	s := tidyStep(project(t), time.Second)
	if s.Status != Degraded || !strings.Contains(s.Output, "Go 1.23") {
		t.Fatalf("want degraded on Go 1.22, got %+v", s)
	}
}

func TestTidyStepFailsOnNewGo(t *testing.T) {
	stubPATH(t, map[string]string{
		"go": `#!/bin/sh
if [ "$1 $2" = "env GOVERSION" ]; then echo go1.23.0; exit 0; fi
if [ "$1" = mod ] && [ "$2" = tidy ]; then echo "some other failure"; exit 1; fi
exit 0
`,
	})
	s := tidyStep(project(t), time.Second)
	if s.Status != Fail {
		t.Fatalf("want fail on Go 1.23, got %+v", s)
	}
}

func TestGateAuditStepCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := auditStep(ctx, project(t), false, time.Second)
	if s.Status != Fail {
		t.Fatalf("want fail on cancelled context, got %+v", s)
	}
	if !strings.Contains(s.Output, "timed out") {
		t.Fatalf("want timed out output, got %q", s.Output)
	}
}
