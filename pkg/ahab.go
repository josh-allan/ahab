// Package ahab runs docker compose operations across a catalogue of stacks.
package ahab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

const maxConcurrentCommands = 4

// Action is a named operation: compose argument lists run in order per stack.
type Action struct {
	Name  string
	Steps [][]string
}

var (
	Start = Action{Name: "start", Steps: [][]string{{"up", "-d"}}}
	// Update pulls registry images, rebuilds local ones against fresh base
	// images, then recreates changed containers. A container keeps the image
	// it was created from, so only the `up -d` step makes a reboot come back
	// on the new version.
	Update  = Action{Name: "update", Steps: [][]string{{"pull", "--ignore-buildable"}, {"build", "--pull"}, {"up", "-d"}}}
	Stop    = Action{Name: "stop", Steps: [][]string{{"stop"}}}
	Down    = Action{Name: "down", Steps: [][]string{{"down"}}}
	Restart = Action{Name: "restart", Steps: [][]string{{"restart"}}}
)

func getDockerDir() (string, error) {
	dir := os.Getenv("DOCKER_DIR")
	if dir == "" {
		return "", errors.New("DOCKER_DIR environment variable is not set")
	}
	if _, err := os.Stat(dir); err != nil {
		return "", fmt.Errorf("DOCKER_DIR: %w", err)
	}
	return dir, nil
}

// ComposeArgs returns the docker argv that runs compose args against s.
func ComposeArgs(s Stack, args ...string) []string {
	var out []string
	if s.Context != "" {
		out = append(out, "--context", s.Context)
	}
	out = append(out, "compose", "-f", s.File)
	return append(out, args...)
}

// stepArgs returns the docker argv for one action step. Plain progress stops
// compose redrawing the terminal with cursor movement, which garbles output
// when several stacks share it.
func stepArgs(s Stack, step []string) []string {
	args := append([]string{"--progress", "plain", "--ansi", "never"}, step...)
	return ComposeArgs(s, args...)
}

// RunOn runs a's steps on s in order, stopping at the first failure.
func (a Action) RunOn(ctx context.Context, stdout, stderr io.Writer, s Stack) error {
	for _, step := range a.Steps {
		argv := stepArgs(s, step)
		if _, err := fmt.Fprintf(stdout, "Running: docker %s\n", strings.Join(argv, " ")); err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, "docker", argv...)
		cmd.Stdout, cmd.Stderr = stdout, stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %s: %w", s.File, strings.Join(step, " "), err)
		}
	}
	return nil
}

// Run applies a to the catalogue, or to files when given, at most
// maxConcurrentCommands stacks at a time. contextFlag overrides each
// target's docker context.
func Run(a Action, files []string, contextFlag string) error {
	dir, err := getDockerDir()
	if err != nil {
		return err
	}
	stacks, err := resolveTargets(dir, files, contextFlag)
	if err != nil {
		return err
	}

	fmt.Printf("Running %s on %d stack(s)...\n", a.Name, len(stacks))
	width := 0
	for _, s := range stacks {
		width = max(width, len(s.Name()))
	}
	var termMu sync.Mutex // serialises lines from every stack onto the terminal
	sem := make(chan struct{}, maxConcurrentCommands)
	errs := make([]error, len(stacks))
	var wg sync.WaitGroup
	for i, s := range stacks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			prefix := fmt.Sprintf("%-*s | ", width, s.Name())
			stdout := &lineWriter{mu: &termMu, w: os.Stdout, prefix: prefix}
			stderr := &lineWriter{mu: &termMu, w: os.Stderr, prefix: prefix}
			errs[i] = errors.Join(
				a.RunOn(context.Background(), stdout, stderr, s),
				stdout.Flush(),
				stderr.Flush(),
			)
		}()
	}
	wg.Wait()
	return errors.Join(append(errs, keepCatalogue(dir, a, files, stacks, errs))...)
}

// keepCatalogue makes `start <file>` add the file to the catalogue and
// `down <file>` remove it, for the stacks that succeeded, and makes a bulk
// update report stacks running outside the catalogue. A failed drift check
// is printed, not returned: the update itself went through.
func keepCatalogue(dir string, a Action, files []string, stacks []Stack, errs []error) error {
	var done []Stack
	for i, s := range stacks {
		if errs[i] == nil {
			done = append(done, s)
		}
	}
	switch {
	case len(files) > 0 && a.Name == Start.Name && len(done) > 0:
		named, err := withContext(done)
		if err != nil {
			return fmt.Errorf("adding to %s: %w", catalogueFile, err)
		}
		if err := remember(dir, named); err != nil {
			return fmt.Errorf("adding to %s: %w", catalogueFile, err)
		}
		fmt.Printf("%s now lists %d started stack(s)\n", catalogueFile, len(named))
	case len(files) > 0 && a.Name == Down.Name && len(done) > 0:
		if err := forget(dir, done); err != nil && !errors.Is(err, ErrNoCatalogue) {
			return fmt.Errorf("removing from %s: %w", catalogueFile, err)
		}
	case len(files) == 0 && a.Name == Update.Name:
		if err := reportDrift(dir); err != nil {
			fmt.Fprintf(os.Stderr, "could not compare running stacks with %s: %v\n", catalogueFile, err)
		}
	}
	return nil
}

// lineWriter prefixes each line and writes it whole, so concurrent stacks
// interleave by line instead of tearing each other's output mid-line.
// A single lineWriter is not safe for concurrent use.
type lineWriter struct {
	mu     *sync.Mutex // shared by every lineWriter writing to the same terminal
	w      io.Writer
	prefix string
	buf    []byte // partial line awaiting its newline
}

func (l *lineWriter) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		if err := l.emit(l.buf[:i+1]); err != nil {
			return 0, err
		}
		l.buf = l.buf[i+1:]
	}
}

// Flush writes any trailing partial line, terminated with a newline.
func (l *lineWriter) Flush() error {
	if len(l.buf) == 0 {
		return nil
	}
	line := append(l.buf, '\n')
	l.buf = nil
	return l.emit(line)
}

func (l *lineWriter) emit(line []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err := fmt.Fprintf(l.w, "%s%s", l.prefix, line)
	return err
}

// List prints each catalogued stack with its context.
func List() error {
	stacks, err := LoadCatalogue()
	if err != nil {
		return err
	}
	for _, s := range stacks {
		fmt.Printf("%-10s %s\n", s.Context, s.File)
	}
	return nil
}

// Status reports "running", "partial", "stopped", or "unknown" for s.
func Status(s Stack) string {
	out, err := exec.Command("docker", ComposeArgs(s, "ps", "--all", "--format", "json")...).Output()
	if err != nil {
		return "unknown"
	}
	return statusOf(out)
}

// statusOf classifies `compose ps --format json` output (one object per line).
func statusOf(out []byte) string {
	var running, total int
	for _, line := range strings.Split(string(out), "\n") {
		var c struct{ State string }
		if json.Unmarshal([]byte(line), &c) != nil {
			continue
		}
		total++
		if c.State == "running" {
			running++
		}
	}
	switch running {
	case 0:
		return "stopped"
	case total:
		return "running"
	default:
		return "partial"
	}
}
