package clean

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanMeasuresOnly(t *testing.T) {
	cache := t.TempDir()
	if err := os.WriteFile(filepath.Join(cache, "blob"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOCACHE", cache)
	rep, err := Run(Options{CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Applied || rep.Before["GOCACHE"] < 1<<20 {
		t.Fatalf("want measured cache and no apply, got %+v", rep)
	}
}

func TestCleanApplyRunsGoClean(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "calls.log")
	cache := t.TempDir()
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\nif [ \"$1\" = env ]; then echo " + cache + "; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	rep, err := Run(Options{CWD: t.TempDir(), Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Commands) == 0 || !strings.Contains(rep.Commands[0], "clean -cache -testcache") {
		t.Fatalf("unexpected commands: %+v", rep.Commands)
	}
}

func TestCleanThresholdSkips(t *testing.T) {
	t.Setenv("GOCACHE", t.TempDir()) // cache vide
	rep, err := Run(Options{CWD: t.TempDir(), Apply: true, MinMB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Commands) != 0 {
		t.Fatalf("want no commands ran, got %+v", rep.Commands)
	}
	if len(rep.Skipped) != 1 || rep.Skipped[0] != "GOCACHE below threshold" {
		t.Fatalf("want GOCACHE skip recorded, got %+v", rep.Skipped)
	}
}

func TestCleanModcacheThresholdIndependent(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "calls.log")
	cacheDir := t.TempDir() // GOCACHE: empty, below threshold
	modCacheDir := t.TempDir()
	blob := filepath.Join(modCacheDir, "blob")
	f, err := os.Create(blob)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(2 << 20); err != nil { // sparse: DirSize sees the size
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\n" +
		"if [ \"$1\" = env ] && [ \"$2\" = GOCACHE ]; then echo " + cacheDir + "; fi\n" +
		"if [ \"$1\" = env ] && [ \"$2\" = GOMODCACHE ]; then echo " + modCacheDir + "; fi\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	rep, err := Run(Options{CWD: t.TempDir(), Apply: true, ModCache: true, MinMB: 1})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(rep.Commands, "\n")
	if !strings.Contains(joined, "go clean -modcache") {
		t.Fatalf("want modcache clean to run, commands=%v skipped=%v", rep.Commands, rep.Skipped)
	}
	if strings.Contains(joined, "-testcache") {
		t.Fatalf("want GOCACHE clean skipped, commands=%v", rep.Commands)
	}
	found := false
	for _, s := range rep.Skipped {
		if s == "GOCACHE below threshold" {
			found = true
		}
	}
	if !found {
		t.Fatalf("want GOCACHE skip recorded, skipped=%v", rep.Skipped)
	}
}
