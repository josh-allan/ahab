package ahab

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// writeCatalogue replaces dir/.ahabstacks with stacks.
func writeCatalogue(dir string, stacks []Stack) error {
	return os.WriteFile(filepath.Join(dir, catalogueFile), []byte(formatCatalogue(dir, stacks)), 0o644)
}

// remember adds stacks to the catalogue, replacing an entry for the same file,
// and creates the catalogue when there is none. Every stack needs a context.
func remember(dir string, stacks []Stack) error {
	catalogue, err := readCatalogue(dir)
	if err != nil && !errors.Is(err, ErrNoCatalogue) {
		return err
	}
	for _, s := range stacks {
		catalogue = slices.DeleteFunc(catalogue, func(c Stack) bool { return c.File == s.File })
		catalogue = append(catalogue, s)
	}
	slices.SortFunc(catalogue, func(a, b Stack) int {
		return cmp.Or(cmp.Compare(a.Context, b.Context), cmp.Compare(a.File, b.File))
	})
	return writeCatalogue(dir, catalogue)
}

// forget removes the stacks' files from the catalogue.
func forget(dir string, stacks []Stack) error {
	catalogue, err := readCatalogue(dir)
	if err != nil {
		return err
	}
	catalogue = slices.DeleteFunc(catalogue, func(c Stack) bool {
		return slices.ContainsFunc(stacks, func(s Stack) bool { return s.File == c.File })
	})
	return writeCatalogue(dir, catalogue)
}

// drift returns the running stacks the catalogue lacks, and the catalogued
// stacks with nothing running.
func drift(catalogue, running []Stack) (untracked, stopped []Stack) {
	for _, s := range running {
		if !slices.Contains(catalogue, s) {
			untracked = append(untracked, s)
		}
	}
	for _, s := range catalogue {
		if !slices.Contains(running, s) {
			stopped = append(stopped, s)
		}
	}
	return untracked, stopped
}

// liveStacks lists the stacks running in every docker context.
func liveStacks() ([]Stack, error) {
	out, err := exec.Command("docker", "context", "ls", "--format", "{{.Name}}").Output()
	if err != nil {
		return nil, fmt.Errorf("docker context ls: %w", err)
	}
	return runningStacks(strings.Fields(string(out)))
}

// withContext names docker's current context on stacks that have none, so
// their catalogue entries stay right if the current context changes.
func withContext(stacks []Stack) ([]Stack, error) {
	current := ""
	out := slices.Clone(stacks)
	for i, s := range out {
		if s.Context != "" {
			continue
		}
		if current == "" {
			name, err := exec.Command("docker", "context", "show").Output()
			if err != nil {
				return nil, fmt.Errorf("docker context show: %w", err)
			}
			current = strings.TrimSpace(string(name))
		}
		out[i].Context = current
	}
	return out, nil
}

// reportDrift prints the stacks running outside the catalogue and the
// catalogued stacks that are not running, against what is in dir.
func reportDrift(dir string) error {
	catalogue, err := readCatalogue(dir)
	if err != nil {
		return err
	}
	running, err := liveStacks()
	if err != nil {
		return err
	}
	untracked, stopped := drift(catalogue, running)
	for _, s := range untracked {
		fmt.Fprintf(os.Stderr, "running but not in %s: %s %s (ahab down it, or ahab start it to keep it)\n",
			catalogueFile, s.Context, s.File)
	}
	for _, s := range stopped {
		fmt.Fprintf(os.Stderr, "in %s but not running: %s %s\n", catalogueFile, s.Context, s.File)
	}
	return nil
}
