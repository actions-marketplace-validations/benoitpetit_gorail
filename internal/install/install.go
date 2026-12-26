// Package install copies the embedded gorail skill into coding-agent skill directories.
package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/benoitpetit/gorail/skills"
)

// Result is one installation outcome.
type Result struct {
	Agent string `json:"agent"`
	Path  string `json:"path"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type agent struct{ name, detectDir, skillsDir string }

func agents() []agent {
	return []agent{
		{"claude", ".claude", ".claude/skills"},
		{"codex", ".codex", ".codex/skills"},
		{"gemini", ".gemini", ".gemini/skills"},
		{"cursor", ".cursor", ".cursor/skills"},
		{"opencode", ".config/opencode", ".config/opencode/skills"},
		{"hermes", ".hermes", ".hermes/skills"},
		{"agents", ".agents", ".agents/skills"},
	}
}

// Agent is one install target.
type Agent struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Detected bool   `json:"detected"`
}

// Options select where to install.
type Options struct {
	Targets []string // agent names; empty means every detected agent
	All     bool     // every agent dir, even undetected
	Project string   // install into <project>/.agents/skills/gorail
	Force   bool     // overwrite an existing skill instead of refusing
}

// Agents lists every target with its destination and whether it is detected.
func Agents() ([]Agent, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("home dir: %w", err)
	}
	var out []Agent
	for _, a := range agents() {
		_, statErr := os.Stat(filepath.Join(home, filepath.FromSlash(a.detectDir)))
		out = append(out, Agent{
			Name:     a.name,
			Path:     filepath.Join(home, filepath.FromSlash(a.skillsDir), skills.Root),
			Detected: statErr == nil,
		})
	}
	return out, nil
}

// Run installs the skill and returns one Result per destination.
func Run(opts Options) ([]Result, error) {
	if opts.Project != "" {
		dst := filepath.Join(opts.Project, ".agents", "skills", skills.Root)
		return []Result{copyTo("project", opts.Project, dst, opts.Force)}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("home dir: %w", err)
	}
	wanted, err := targetSet(opts.Targets)
	if err != nil {
		return nil, err
	}
	var res []Result
	for _, a := range agents() {
		if len(wanted) > 0 && !wanted[a.name] {
			continue
		}
		_, statErr := os.Stat(filepath.Join(home, filepath.FromSlash(a.detectDir)))
		if !opts.All && len(wanted) == 0 && statErr != nil {
			continue
		}
		res = append(res, copyTo(a.name, home, filepath.Join(home, filepath.FromSlash(a.skillsDir), skills.Root), opts.Force))
	}
	if len(res) == 0 {
		return nil, fmt.Errorf("no matching agent found; use --target NAME, --all or --project DIR")
	}
	return res, nil
}

// targetSet validates requested agent names and returns them as a set.
func targetSet(names []string) (map[string]bool, error) {
	if len(names) == 0 {
		return map[string]bool{}, nil
	}
	known := map[string]bool{}
	var all []string
	for _, a := range agents() {
		known[a.name] = true
		all = append(all, a.name)
	}
	set := map[string]bool{}
	for _, n := range names {
		if !known[n] {
			return nil, fmt.Errorf("unknown agent %q (choose from %s)", n, strings.Join(all, ", "))
		}
		set[n] = true
	}
	return set, nil
}

func symlinkedParent(root, dst string) (bool, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false, err
	}
	dstAbs, err := filepath.Abs(dst)
	if err != nil {
		return false, err
	}
	rel, err := filepath.Rel(rootAbs, dstAbs)
	if err != nil {
		return false, err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false, fmt.Errorf("skill destination %q is outside install root %q", dst, root)
	}
	parts := strings.Split(rel, string(os.PathSeparator))
	current := rootAbs
	for _, part := range parts[:len(parts)-1] {
		current = filepath.Join(current, part)
		fi, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return true, nil
		}
	}
	return false, nil
}

func copyTo(name, root, dst string, force bool) Result {
	r := Result{Agent: name, Path: dst}
	if symlink, err := symlinkedParent(root, dst); err != nil {
		r.Error = err.Error()
		return r
	} else if symlink {
		r.Error = "refusing to install through symlinked skill parent"
		return r
	}
	if !force {
		fi, err := os.Lstat(dst)
		if err == nil && fi.Mode()&os.ModeSymlink != 0 {
			r.Error = "refusing to install into symlinked skill directory"
			return r
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			r.Error = err.Error()
			return r
		}
		exists, err := existsIn(dst)
		if err != nil {
			r.Error = err.Error()
			return r
		}
		if exists {
			r.Error = "skill already exists; use --force to overwrite"
			return r
		}
	}
	if force {
		if fi, err := os.Lstat(dst); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				r.Error = "refusing to replace symlinked skill directory"
				return r
			}
			if rerr := os.RemoveAll(dst); rerr != nil {
				r.Error = rerr.Error()
				return r
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			r.Error = err.Error()
			return r
		}
	}
	err := fs.WalkDir(skills.FS, skills.Root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel := p[len(skills.Root):]
		out := filepath.Join(dst, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		data, readErr := fs.ReadFile(skills.FS, p)
		if readErr != nil {
			return readErr
		}
		return os.WriteFile(out, data, 0o644)
	})
	if err != nil {
		r.Error = err.Error()
		return r
	}
	r.OK = true
	return r
}

// existsIn reports whether any file of the embedded skill already exists under
// root. Checked before writing so a refusal never leaves a half-copied skill.
func existsIn(root string) (bool, error) {
	found := false
	err := fs.WalkDir(skills.FS, skills.Root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		out := filepath.Join(root, filepath.FromSlash(p[len(skills.Root):]))
		if _, err := os.Stat(out); err == nil {
			found = true
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return found, nil
}
