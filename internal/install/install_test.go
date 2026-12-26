package install

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallDetectedTargets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, d := range []string{".claude", ".config/opencode"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	res, err := Run(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("want 2 detected agents, got %+v", res)
	}
	for _, r := range res {
		if _, err := os.Stat(filepath.Join(r.Path, "SKILL.md")); err != nil {
			t.Errorf("%s: %v", r.Agent, err)
		}
		if _, err := os.Stat(filepath.Join(r.Path, "index.md")); err != nil {
			t.Errorf("%s: embedded index missing: %v", r.Agent, err)
		}
	}
}

func TestInstallAllTargetAndProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	res, err := Run(Options{All: true})
	if err != nil || len(res) != 7 {
		t.Fatalf("want 7 agents, got %d: %v", len(res), err)
	}
	if res, _ := Run(Options{Targets: []string{"codex"}}); len(res) != 1 || res[0].Agent != "codex" {
		t.Fatalf("want codex only, got %+v", res)
	}
	proj := t.TempDir()
	if res, _ := Run(Options{Project: proj}); len(res) != 1 {
		t.Fatal("want one project result")
	} else if _, err := os.Stat(filepath.Join(proj, ".agents", "skills", "gorail", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
}

func TestInstallMultipleTargets(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	res, err := Run(Options{Targets: []string{"codex", "hermes"}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range res {
		got[r.Agent] = true
	}
	if len(res) != 2 || !got["codex"] || !got["hermes"] {
		t.Fatalf("want codex and hermes, got %+v", res)
	}
}

func TestInstallUnknownTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, err := Run(Options{Targets: []string{"nope"}})
	if err == nil || !strings.Contains(err.Error(), "unknown agent") {
		t.Fatalf("want an unknown-agent error, got %v", err)
	}
}

func TestInstallDoesNotOverwriteWithoutForce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if _, err := Run(Options{All: true}); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(home, ".hermes", "skills", "gorail", "SKILL.md")
	original, readErr := os.ReadFile(skill)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if err := os.WriteFile(skill, []byte("poison"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Run(Options{All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.OK {
			t.Errorf("%s: expected a refusal to overwrite, got OK", r.Agent)
		}
		if !strings.Contains(r.Error, "--force") {
			t.Errorf("%s: want --force guidance, got %q", r.Agent, r.Error)
		}
	}
	got, err := os.ReadFile(skill)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "poison" {
		t.Fatal("install overwrote an existing skill without --force")
	}

	res, err = Run(Options{All: true, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if !r.OK {
			t.Errorf("%s: forced install failed: %s", r.Agent, r.Error)
		}
	}
	got, err = os.ReadFile(skill)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatal("--force did not restore the existing skill")
	}
}

func TestInstallAgentsList(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".hermes"), 0o755); err != nil {
		t.Fatal(err)
	}
	ags, err := Agents()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, a := range ags {
		if a.Name == "hermes" {
			found["hermes"] = a.Detected
		}
		if a.Name == "claude" && a.Detected {
			t.Error("claude was not created and must not be detected")
		}
	}
	if ok, seen := found["hermes"]; !seen || !ok {
		t.Fatalf("hermes should be listed and detected, got %+v", found)
	}
}

func TestInstallForcePurgesStaleFiles(t *testing.T) {
	proj := t.TempDir()
	if _, err := Run(Options{Project: proj}); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(proj, ".agents", "skills", "gorail")
	stale := filepath.Join(dst, "STALE-OLD.md")
	if err := os.WriteFile(stale, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Run(Options{Project: proj, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("force reinstall must succeed: %+v", res)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("want stale file purged, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "SKILL.md")); err != nil {
		t.Fatalf("skill must be reinstalled after purge: %v", err)
	}
}

func TestInstallRefusesSymlinkedSkillDir(t *testing.T) {
	proj := t.TempDir()
	outside := t.TempDir()
	sentinel := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(proj, ".agents", "skills", "gorail")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dst); err != nil {
		t.Fatal(err)
	}
	res, err := Run(Options{Project: proj, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Error, "symlink") {
		t.Fatalf("want symlink refusal, got %+v", res)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
		t.Fatalf("sentinel must be untouched: %v %q", err, data)
	}
	if _, err := os.Stat(filepath.Join(outside, "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("nothing must be written through the symlink, stat err = %v", err)
	}
}

func TestInstallRefusesEmptySymlinkedSkillDirWithoutForce(t *testing.T) {
	proj := t.TempDir()
	outside := t.TempDir()
	dst := filepath.Join(proj, ".agents", "skills", "gorail")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dst); err != nil {
		t.Fatal(err)
	}

	res, err := Run(Options{Project: proj})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Error, "symlink") {
		t.Fatalf("want symlink refusal, got %+v", res)
	}
	if _, err := os.Stat(filepath.Join(outside, "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("nothing must be written through the symlink, stat err = %v", err)
	}
}

func TestInstallRefusesSymlinkedSkillParents(t *testing.T) {
	proj := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(proj, ".agents")); err != nil {
		t.Fatal(err)
	}

	res, err := Run(Options{Project: proj})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Error, "symlink") {
		t.Fatalf("want symlink refusal, got %+v", res)
	}
	if _, err := os.Stat(filepath.Join(outside, "skills", "gorail", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("nothing must be written through a parent symlink, stat err = %v", err)
	}
}
