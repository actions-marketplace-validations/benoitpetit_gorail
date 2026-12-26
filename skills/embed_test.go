package skills

import (
	"io/fs"
	"strings"
	"testing"
)

func TestEmbeddedSkillFiles(t *testing.T) {
	want := []string{
		"gorail/SKILL.md",
		"gorail/index.md",
		"gorail/assets/ci.yml", "gorail/assets/gitignore", "gorail/assets/golangci.yml", "gorail/assets/justfile",
		"gorail/references/agent-pitfalls.md", "gorail/references/build-and-cache.md",
		"gorail/references/fast-iteration.md", "gorail/references/idiomatic-and-lints.md",
		"gorail/references/module-stack.md", "gorail/references/porting-to-go.md",
		"gorail/references/project-templates.md", "gorail/references/resources-and-performance.md",
		"gorail/references/release-and-sync.md", "gorail/references/security.md",
	}
	for _, p := range want {
		if _, err := fs.Stat(FS, p); err != nil {
			t.Errorf("missing %s", p)
		}
	}
}

func TestEmbeddedSkillIndexUsesPortableMarkdownLinks(t *testing.T) {
	data, err := fs.ReadFile(FS, "gorail/index.md")
	if err != nil {
		t.Fatal(err)
	}
	index := string(data)
	if strings.Contains(index, "[[") {
		t.Fatal("index must use portable Markdown links, not graph-only wikilinks")
	}
	if !strings.Contains(index, "](SKILL.md)") {
		t.Error("index is missing a portable link to SKILL.md")
	}
	for _, target := range []string{
		"references/agent-pitfalls.md",
		"references/build-and-cache.md",
		"references/fast-iteration.md",
		"references/idiomatic-and-lints.md",
		"references/module-stack.md",
		"references/porting-to-go.md",
		"references/project-templates.md",
		"references/release-and-sync.md",
		"references/resources-and-performance.md",
		"references/security.md",
	} {
		if !strings.Contains(index, "]("+target+")") {
			t.Errorf("index is missing portable link to %s", target)
		}
		if _, err := fs.Stat(FS, "gorail/"+target); err != nil {
			t.Errorf("index target %s is not embedded: %v", target, err)
		}
	}
}
