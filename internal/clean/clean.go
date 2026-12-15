// Package clean measures and compacts the Go build cache.
package clean

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/benoitpetit/gorail/internal/doctor"
)

// Report is the clean result.
type Report struct {
	Applied     bool             `json:"applied"`
	Before      map[string]int64 `json:"before_bytes"`
	After       map[string]int64 `json:"after_bytes,omitempty"`
	Freed       int64            `json:"freed_bytes,omitempty"`
	Commands    []string         `json:"commands"`
	Skipped     []string         `json:"skipped,omitempty"`
	ThresholdMB int64            `json:"threshold_mb"`
}

// Options control a run.
type Options struct {
	CWD      string
	Apply    bool
	ModCache bool  // also drop the module cache (re-download needed)
	MinMB    int64 // only clean a cache when it exceeds this many MiB (per cache)
}

func goEnv(key string) string {
	out, err := exec.CommandContext(context.Background(), "go", "env", key).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func measure() map[string]int64 {
	m := map[string]int64{}
	for _, k := range []string{"GOCACHE", "GOMODCACHE"} {
		if dir := goEnv(k); dir != "" {
			m[k] = doctor.DirSize(dir)
		}
	}
	return m
}

// Run reports cache sizes and, with Apply, runs `go clean`. The MinMB
// threshold applies per cache: a cache below it is skipped (recorded in
// Skipped) without affecting the other cache's clean.
func Run(opts Options) (*Report, error) {
	r := &Report{Applied: opts.Apply, Before: measure(), Commands: []string{}, ThresholdMB: opts.MinMB}
	threshold := opts.MinMB * 1024 * 1024
	type invocation struct {
		label string
		args  []string
	}
	var invocations []invocation
	if r.Before["GOCACHE"] >= threshold {
		invocations = append(invocations, invocation{"go clean -cache -testcache", []string{"clean", "-cache", "-testcache"}})
	} else {
		r.Skipped = append(r.Skipped, "GOCACHE below threshold")
	}
	if opts.ModCache {
		if r.Before["GOMODCACHE"] >= threshold {
			invocations = append(invocations, invocation{"go clean -modcache", []string{"clean", "-modcache"}})
		} else {
			r.Skipped = append(r.Skipped, "GOMODCACHE below threshold")
		}
	}
	for _, inv := range invocations {
		r.Commands = append(r.Commands, inv.label)
	}
	if !opts.Apply {
		return r, nil
	}
	for _, inv := range invocations {
		cmd := exec.CommandContext(context.Background(), "go", inv.args...)
		cmd.Dir = opts.CWD
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("go clean: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	if len(invocations) > 0 {
		r.After = measure()
		for k, b := range r.Before {
			r.Freed += b - r.After[k]
		}
	}
	return r, nil
}
