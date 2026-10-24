// windows_dpi.go holds the DPI-awareness prelude shared by every Windows
// GUI/screenshot payload (winuiScript, ssh-windows Screenshot).
//
// A thread that has not declared DPI awareness receives *virtualized* metrics
// from user32 on a scaled display: at 200% scaling,
// Screen::PrimaryScreen.Bounds reports half the physical pixel count, so a
// CopyFromScreen grab crops the desktop to the top-left quadrant. Cursor APIs
// also use virtualized coordinates, whereas UI Automation reports physical
// bounding rectangles. This is the "screenshot is
// 1388x816 but the display is 2776x1632" failure on the Windows QA VMs,
// which run at 200%.
//
// Declaring per-monitor v2 awareness at the top of the payload, before any
// measurement or click, makes every subsequent metric physical-pixel
// accurate, so screenshot pixels and click-at coordinates share one space.
// SetThreadDpiAwarenessContext is Win10 1607+; the SetProcessDPIAware
// fallback covers older hosts, including systems that return NULL for an
// unsupported awareness context instead of throwing.
package transport

// winDpiAwarenessContext is DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2.
const winDpiAwarenessContext = "-4"

// winDpiAwarenessScript returns the PowerShell lines that flip the current
// thread to per-monitor-v2 DPI awareness. Callers must place them FIRST in
// the payload, before loading UI assemblies, measuring screens, or sending
// input. The lines are newline-terminated so they can be prepended directly.
func winDpiAwarenessScript() string {
	return `try {
  Add-Type -MemberDefinition '[DllImport("user32.dll")]public static extern IntPtr SetThreadDpiAwarenessContext(IntPtr ctx);[DllImport("user32.dll")]public static extern bool SetProcessDPIAware();' -Name Dpi -Namespace W -PassThru | Out-Null
  $dpiContext = [IntPtr]::Zero
  try { $dpiContext = [W.Dpi]::SetThreadDpiAwarenessContext([IntPtr]::new(` + winDpiAwarenessContext + `)) } catch {}
  if ($dpiContext -eq [IntPtr]::Zero) { [void][W.Dpi]::SetProcessDPIAware() }
} catch {}
`
}
