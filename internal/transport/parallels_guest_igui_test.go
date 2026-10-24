package transport

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/edihasaj/vmlab/internal/target"
)

// iguiStub installs a prlctl stand-in that decodes each -EncodedCommand
// payload (UTF-16LE base64) into its own file under dir/calls, prints OK on
// stdout (so completion polls succeed immediately), and exits failCode when the
// decoded payload contains failMarker (empty = never fail).
func iguiStub(t *testing.T, dir, failMarker string, failCode int) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("prlctl stub uses a POSIX shell")
	}
	calls := filepath.Join(dir, "calls")
	if err := os.MkdirAll(calls, 0o755); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!/bin/sh
for a; do last=$a; done
dec=$(printf %%s "$last" | base64 -d | iconv -f UTF-16LE -t UTF-8)
f=%q/call.$$.$(date +%%s%%N)
printf '%%s\n' "$dec" > "$f"
if [ -n %q ] && printf %%s "$dec" | grep -qF %q; then
  echo "schtasks: access denied" >&2
  exit %d
fi
echo OK
`, calls, failMarker, failMarker, failCode)
	if err := os.WriteFile(filepath.Join(dir, "prlctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	withPath(t, dir)
	return calls
}

func readIguiCalls(t *testing.T, calls string) []string {
	t.Helper()
	entries, err := os.ReadDir(calls)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(calls, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(b))
	}
	return out
}

func iguiTarget() target.Target {
	return target.Target{
		Name:      "win11",
		Transport: "parallels-guest",
		Settings: map[string]any{
			"parallels": map[string]any{"vm": "Windows 11", "guiSession": "interactive"},
		},
	}
}

var iguiSuffixRE = regexp.MustCompile(`vmlab-gui-([0-9]+-[0-9]+-[0-9]+)`)

// Overlapping interactive GUI calls must stage into separate guest files and
// schedule separate tasks, each with its own cleanup, and never touch the old
// fixed paths/task name.
func TestParallelsInteractiveGUIConcurrentCallsAreIsolated(t *testing.T) {
	dir := t.TempDir()
	calls := iguiStub(t, dir, "", 0)
	tr := NewParallelsGuest().(*parallelsGuestTransport)

	const n = 3
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = tr.runInteractiveGUI(context.Background(), iguiTarget(), GUIAction{Kind: "key"}, "Write-Output hi", io.Discard)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}

	all := strings.Join(readIguiCalls(t, calls), "\n")
	if strings.Contains(all, `vmlab-gui.ps1`) || strings.Contains(all, `vmlab-gui-task.cmd`) ||
		strings.Contains(all, `vmlab-gui-out.txt`) || strings.Contains(all, `vmlab-gui-done.txt`) ||
		regexp.MustCompile(`vmlabGui\b[^-]`).MatchString(all) {
		t.Errorf("fixed shared guest paths or task name still in use:\n%s", all)
	}
	suffixes := map[string]bool{}
	for _, m := range iguiSuffixRE.FindAllStringSubmatch(all, -1) {
		suffixes[m[1]] = true
	}
	if len(suffixes) != n {
		t.Fatalf("expected %d distinct per-call path sets, got %d: %v", n, len(suffixes), suffixes)
	}
	for suffix := range suffixes {
		name := "vmlabGui-" + suffix
		if !strings.Contains(all, "schtasks /delete /tn '"+name+"' /f") {
			t.Errorf("no cleanup for task %s", name)
		}
		if !strings.Contains(all, "'C:\\Users\\Public\\vmlab-gui-"+suffix+".done'") {
			t.Errorf("done marker for %s not polled/cleaned", suffix)
		}
	}
}

// A failed schtasks create/run must be reported immediately (not as a silent
// poll timeout), and the staged files and task must still be cleaned up.
func TestParallelsInteractiveGUITaskLaunchFailureIsReportedAndCleaned(t *testing.T) {
	dir := t.TempDir()
	calls := iguiStub(t, dir, "cmd /c", 5)
	tr := NewParallelsGuest().(*parallelsGuestTransport)

	err := tr.runInteractiveGUI(context.Background(), iguiTarget(), GUIAction{Kind: "key"}, "Write-Output hi", io.Discard)
	if err == nil {
		t.Fatal("expected launch failure")
	}
	if !strings.Contains(err.Error(), "launch interactive task") || !strings.Contains(err.Error(), "exit=5") {
		t.Errorf("error should name the launch step and exit code, got: %v", err)
	}
	all := strings.Join(readIguiCalls(t, calls), "\n")
	if strings.Contains(all, "Get-Content -LiteralPath 'C:\\Users\\Public\\vmlab-gui-") {
		t.Errorf("must not poll for completion after a failed launch:\n%s", all)
	}
	if !strings.Contains(all, "schtasks /delete /tn 'vmlabGui-") || !strings.Contains(all, "Remove-Item -LiteralPath 'C:\\Users\\Public\\vmlab-gui-") {
		t.Errorf("failed launch was not cleaned up:\n%s", all)
	}
}

func TestParallelsInteractiveGUIRunsGetUniquePaths(t *testing.T) {
	run := newIguiRun()
	other := newIguiRun()
	if run.name == other.name || run.script == other.script || run.done == other.done || run.out == other.out || run.task == other.task {
		t.Fatalf("runs must not share paths: %+v %+v", run, other)
	}
	if got := run.cleanupScript(); !strings.Contains(got, run.name) || !strings.Contains(got, run.done) {
		t.Errorf("cleanup script must cover own task and files: %s", got)
	}
}
