package transport

import (
	"strings"
	"testing"
)

// assertDpiFirst checks the per-monitor-v2 call precedes every API whose
// results depend on DPI awareness.
func assertDpiFirst(t *testing.T, script string, later ...string) {
	t.Helper()
	dpi := strings.Index(script, "SetThreadDpiAwarenessContext")
	if dpi < 0 {
		t.Fatalf("payload missing DPI awareness prelude:\n%s", script)
	}
	if !strings.Contains(script, "IntPtr]::new(-4)") {
		t.Errorf("prelude must request PER_MONITOR_AWARE_V2 (-4):\n%s", script)
	}
	for _, api := range later {
		i := strings.Index(script, api)
		if i < 0 {
			t.Errorf("payload missing %q:\n%s", api, script)
			continue
		}
		if i < dpi {
			t.Errorf("%q appears before the DPI prelude", api)
		}
	}
}

func TestWinuiScriptDeclaresDPIAwarenessBeforeCoordinates(t *testing.T) {
	script, err := winuiScript(GUIAction{Kind: "click-at", Extra: map[string]any{"x": 1200, "y": 800}})
	if err != nil {
		t.Fatal(err)
	}
	assertDpiFirst(t, script, "UIAutomationClient", "System.Windows.Forms", "SetCursorPos(1200, 800)")
}

func TestWinuiScriptEveryKindCarriesDPIPrelude(t *testing.T) {
	for _, a := range []GUIAction{
		{Kind: "click", Selector: "OK"},
		{Kind: "click-text", Text: "Accept"},
		{Kind: "tree"},
		{Kind: "observe"},
	} {
		script, err := winuiScript(a)
		if err != nil {
			t.Fatalf("%s: %v", a.Kind, err)
		}
		assertDpiFirst(t, script, "UIAutomationClient")
	}
}

func TestWinScreenshotScriptDeclaresDPIAwarenessBeforeBounds(t *testing.T) {
	script := winScreenshotScript(`C:\Users\Public\shot.png`)
	assertDpiFirst(t, script, "System.Windows.Forms", "PrimaryScreen.Bounds", "CopyFromScreen")
	if !strings.Contains(script, `C:\Users\Public\shot.png`) {
		t.Errorf("screenshot path missing:\n%s", script)
	}
}

func TestWinDPIAwarenessFallsBackWhenContextIsRejected(t *testing.T) {

	script := winDpiAwarenessScript()
	if !strings.Contains(script, "if ($dpiContext -eq [IntPtr]::Zero)") ||
		!strings.Contains(script, "[void][W.Dpi]::SetProcessDPIAware()") {
		t.Fatal("Windows can reject a DPI context by returning NULL; the process fallback must handle it")
	}
}
