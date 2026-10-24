package transport

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/edihasaj/vmlab/internal/target"
)

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}

// firstMeaningfulLine returns the first stderr line that is not an OpenSSH
// advisory banner. Modern OpenSSH clients print a multi-line "** WARNING:
// connection is not using a post-quantum key exchange algorithm" notice to
// stderr on every connect; it is benign and must not mask the real error.
func firstMeaningfulLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "**") {
			continue
		}
		return trimmed
	}
	return firstLine(strings.TrimSpace(s))
}

// sshWindowsTransport runs commands on a remote Windows host over the OpenSSH
// server that ships with Windows 10/11 + Windows Server (the modern norm).
//
// The wire protocol is plain SSH so it works for every "Windows with OpenSSH"
// path: Parallels-Windows on a Mac, Azure/EC2 Windows, Hyper-V VMs already
// running, bare-metal Windows boxes, etc. What changes vs. transport/ssh is
// the *guest-side* shell: Windows runs cmd.exe / powershell.exe instead of a
// POSIX shell, and their quoting rules are incompatible with POSIX quoting.
//
// To dodge layered Windows quoting entirely, the default shell is pwsh with
// `-EncodedCommand` (UTF-16LE base64). The agent assembles one PowerShell
// pipeline like `& 'arg0' 'arg1' …` with single-quote escaping (PowerShell's
// rule is `”` for a literal single quote), encodes it, and ships it through
// ssh as a single inert token. No shell on either side gets a chance to
// re-interpret special characters.
//
// Settings (all under ssh.*):
//
//	ssh.host        required
//	ssh.user        defaults to "Administrator"
//	ssh.port        defaults to "22"
//	ssh.identity    path to private key
//	ssh.knownHosts  pin host keys
//	ssh.strictHost  default "yes" — flip to "accept-new" for first-contact
//	ssh.shell       "pwsh" (default) | "powershell" | "cmd" | "none"
//	                 - pwsh/powershell: -EncodedCommand path (recommended)
//	                 - cmd: cmd.exe /c <best-effort-quoted>
//	                 - none: joins args with spaces verbatim (caller owns
//	                   quoting; useful when the remote is wrapped by a
//	                   ForceCommand that already does its own parsing)
type sshWindowsTransport struct{}

// NewSSHWindows returns the ssh-windows transport.
func NewSSHWindows() Transport { return &sshWindowsTransport{} }

func (s *sshWindowsTransport) Name() string { return "ssh-windows" }

func (s *sshWindowsTransport) Capabilities() Caps {
	return Caps{Shell: true, Sync: true, Install: true, Screenshot: true, GUI: true}
}

func (s *sshWindowsTransport) Doctor(ctx context.Context, t target.Target) Health {
	if !haveBinary("ssh") {
		return Health{OK: false, Message: "ssh not on PATH"}
	}
	if t.SettingString("ssh", "host") == "" {
		return Health{OK: false, Message: "ssh.host is required"}
	}
	// Probe with an executable present on every Windows host. vmlab ships argv
	// via the `& 'arg0' …` invoke pattern, so the probe must be an invocable
	// command (hostname.exe) — a bare PowerShell expression like
	// `$PSVersionTable...` becomes `& '$PSVersionTable...'`, which fails and
	// reports a false-negative.
	probe := []string{"hostname"}
	if winShell(t) == "cmd" {
		probe = []string{"ver"}
	}
	args, err := winSSHArgs(t, probe)
	if err != nil {
		return Health{OK: false, Message: err.Error()}
	}
	var errBuf bytes.Buffer
	res, err := runExternal(ctx, "ssh", args, io.Discard, &errBuf)
	if err != nil {
		return Health{OK: false, Message: err.Error()}
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			msg = fmt.Sprintf("ssh exit=%d", res.ExitCode)
		} else {
			msg = fmt.Sprintf("ssh exit=%d: %s", res.ExitCode, firstMeaningfulLine(msg))
		}
		return Health{OK: false, Message: msg}
	}
	return Health{OK: true, Message: "ssh-windows reachable"}
}

func (s *sshWindowsTransport) Sync(ctx context.Context, t target.Target, src string) error {
	host := t.SettingString("ssh", "host")
	user := winSSHUser(t)
	dest := t.SettingString("ssh", "dest")
	if dest == "" {
		// Windows OpenSSH defaults dest of "" to the user's home directory
		// (C:\Users\<user>), which is the sensible parallel to ~ on POSIX.
		dest = "."
	}
	if haveBinary("rsync") {
		rsh := "ssh -o BatchMode=yes -o StrictHostKeyChecking=" + winSSHStrict(t)
		rsh += sshMultiplexOptionString(t)
		if id := t.SettingString("ssh", "identity"); id != "" {
			rsh += " -i " + id + " -o IdentitiesOnly=yes"
		}
		if port := t.SettingString("ssh", "port"); port != "" {
			rsh += " -p " + port
		}
		args := []string{"-az", "--info=stats1", "-e", rsh, src, fmt.Sprintf("%s@%s:%s", user, host, dest)}
		res, err := runExternal(ctx, "rsync", args, io.Discard, io.Discard)
		if err != nil {
			return err
		}
		if res.ExitCode != 0 {
			return fmt.Errorf("rsync exit=%d", res.ExitCode)
		}
		return nil
	}
	if !haveBinary("scp") {
		return fmt.Errorf("ssh-windows: neither rsync nor scp on PATH")
	}
	args := []string{"-q"}
	args = append(args, sshMultiplexArgs(t)...)
	if id := t.SettingString("ssh", "identity"); id != "" {
		args = append(args, "-i", id)
	}
	if port := t.SettingString("ssh", "port"); port != "" {
		args = append(args, "-P", port)
	}
	args = append(args, "-r", src, fmt.Sprintf("%s@%s:%s", user, host, dest))
	res, err := runExternal(ctx, "scp", args, io.Discard, io.Discard)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("scp exit=%d", res.ExitCode)
	}
	return nil
}

func (s *sshWindowsTransport) Run(ctx context.Context, t target.Target, cmd []string, stdout, stderr io.Writer) (Result, error) {
	if len(cmd) == 0 {
		return Result{}, fmt.Errorf("ssh-windows: empty command")
	}
	if t.Setting("ssh", "elevated") == true {
		return s.runElevated(ctx, t, cmd, stdout, stderr)
	}
	args, err := winSSHArgs(t, cmd)
	if err != nil {
		return Result{}, err
	}
	return runExternal(ctx, "ssh", args, stdout, stderr)
}

// runElevated routes the command through the vmlab-elevated scheduled task
// (registered once via `vmlab elevate setup`). Pattern:
//
//  1. Stage the command into C:\ProgramData\vmlab\inbox\next.ps1 (the
//     fixed action target of the scheduled task) and a per-call outbox
//     path for stdout/stderr capture.
//  2. Trigger via `schtasks /run /tn <task>` — runs as SYSTEM, no UAC.
//  3. Poll the outbox for the result marker; surface stdout / stderr /
//     exit-code in the Result.
//
// Concurrency: a per-target file lock prevents two callers from racing the
// shared inbox file. Acquired on the host side (we hold it for the whole
// remote round-trip) rather than the guest side, which avoids a second
// remote round-trip just to coordinate.
func (s *sshWindowsTransport) runElevated(ctx context.Context, t target.Target, cmd []string, stdout, stderr io.Writer) (Result, error) {
	taskName := t.SettingString("ssh", "elevatedTask")
	if taskName == "" {
		taskName = "vmlab-elevated"
	}
	// Compose the PowerShell payload that the SYSTEM task will execute.
	// We capture stdout / stderr / exit-code into the outbox so the host
	// can fetch them deterministically. UTF-8 throughout — Windows PowerShell
	// 5.1 defaults to UTF-16LE; we explicitly set Encoding UTF8 to keep the
	// round-trip lossless.
	payload := winElevatedPayload(cmd)
	inboxScript := payload.scriptBody + "\nGet-Content -Path " + payload.outboxJSON
	// First: drop inbox + stdout/stderr/exit-code marker. Each call uses
	// the same fixed inbox.ps1 (the task's action argument) plus a unique
	// outbox suffix that the host polls for.
	stageScript := fmt.Sprintf(`$ErrorActionPreference='Stop'
$inbox  = 'C:\ProgramData\vmlab\inbox\next.ps1'
$outbox = %s
Remove-Item $outbox -ErrorAction SilentlyContinue
Set-Content -Path $inbox -Value @'
%s
'@ -Encoding UTF8
schtasks /run /tn %s | Out-Null
$deadline = (Get-Date).AddSeconds(%d)
while (-not (Test-Path $outbox) -and (Get-Date) -lt $deadline) { Start-Sleep -Milliseconds 200 }
if (-not (Test-Path $outbox)) { Write-Error 'vmlab-elevated: task did not write outbox in time'; exit 124 }
Get-Content -Raw $outbox
`, posixSingleQuote(payload.outboxPath), inboxScript, posixSingleQuote(taskName), int(elevatedRunTimeout(t).Seconds()))
	args, err := winSSHArgs(t, []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", stageScript})
	if err != nil {
		return Result{}, err
	}
	var raw bytes.Buffer
	res, err := runExternal(ctx, "ssh", args, &raw, stderr)
	if err != nil {
		return res, err
	}
	if res.ExitCode != 0 {
		return res, fmt.Errorf("ssh-windows elevated: stage/run exit=%d", res.ExitCode)
	}
	// raw is the outbox JSON the SYSTEM task wrote. Parse out the wrapped
	// stdout / stderr / exit-code so the caller's Result reflects the
	// elevated execution (not the staging shim).
	return parseElevatedOutbox(raw.Bytes(), stdout, stderr)
}

// elevatedRunTimeout returns the per-call timeout the staging shim waits
// for the SYSTEM task to write its outbox. Default 60s; override via
// ssh.elevatedTimeout (Go duration string).
func elevatedRunTimeout(t target.Target) time.Duration {
	if s := t.SettingString("ssh", "elevatedTimeout"); s != "" {
		if d, err := time.ParseDuration(s); err == nil {
			return d
		}
	}
	return 60 * time.Second
}

// posixSingleQuote wraps a string in PowerShell single quotes, doubling
// embedded single quotes to escape them (PowerShell's standard quoting).
func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func (s *sshWindowsTransport) Shell(ctx context.Context, t target.Target) error {
	host := t.SettingString("ssh", "host")
	if host == "" {
		return fmt.Errorf("ssh-windows: ssh.host is required")
	}
	args := winSSHDialArgs(t, true)
	// drop the trailing "--" — we want an interactive login shell, not a
	// remote command. The remote sshd will pick its default shell (usually
	// cmd.exe on Windows; configure DefaultShell in the registry to switch).
	if n := len(args); n > 0 && args[n-1] == "--" {
		args = args[:n-1]
	}
	return shellInteractive(ctx, "ssh", args)
}

// winScreenshotScript returns the PowerShell payload that grabs the primary
// screen to remotePath as a PNG. The DPI prelude runs first so Bounds reports
// physical pixels (full 2776x1632 at 200%, not the virtualized quadrant).
func winScreenshotScript(remotePath string) string {
	return winDpiAwarenessScript() + strings.Join([]string{
		"Add-Type -AssemblyName System.Windows.Forms;",
		"Add-Type -AssemblyName System.Drawing;",
		"$b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds;",
		"$bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height;",
		"$g = [System.Drawing.Graphics]::FromImage($bmp);",
		"$g.CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size);",
		"$out = " + posixSingleQuote(remotePath) + ";",
		"$bmp.Save($out, [System.Drawing.Imaging.ImageFormat]::Png);",
		"$g.Dispose(); $bmp.Dispose();",
	}, " ")
}

func (s *sshWindowsTransport) Screenshot(ctx context.Context, t target.Target, path string) error {
	// Try a PowerShell-based screen grab: the System.Windows.Forms +
	// System.Drawing route works without any extra packages on stock Windows
	// 10/11 desktops with a primary display. Headless Server Core / SSH-only
	// hosts (no graphics stack loaded) will fail here — that's expected; for
	// those, drive a UI tool over RDP/VNC instead.
	if path == "" {
		return fmt.Errorf("ssh-windows: screenshot needs a destination path")
	}
	remotePath := fmt.Sprintf(`C:\Users\Public\vmlab-shot-%d.png`, time.Now().UnixNano())
	script := winScreenshotScript(remotePath)
	if strings.EqualFold(t.SettingString("ssh", "guiSession"), "interactive") {
		if err := s.runInteractiveGUI(ctx, t, GUIAction{Kind: "screenshot"}, script, io.Discard); err != nil {
			return err
		}
	} else {
		if _, err := s.runPowerShell(ctx, t, script, io.Discard, io.Discard); err != nil {
			return fmt.Errorf("ssh-windows screenshot: %w", err)
		}
	}
	defer s.removeRemoteFile(context.Background(), t, remotePath)
	// Windows reports the temp path with backslashes (C:\Users\...\vmlab-shot.png).
	// scp treats backslashes as escape characters in the remote spec, so the pull
	// silently resolves the wrong path and fails — forward slashes are accepted by
	// Windows OpenSSH and survive scp's remote-path parsing intact.
	remotePath = strings.ReplaceAll(remotePath, "\\", "/")
	// Pull the PNG back via scp. rsync would also work but scp is universal.
	host := t.SettingString("ssh", "host")
	user := winSSHUser(t)
	args := []string{"-q", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=" + winSSHStrict(t)}
	if id := t.SettingString("ssh", "identity"); id != "" {
		// IdentitiesOnly stops ssh/scp offering every agent key first, which
		// otherwise trips "Too many authentication failures" before the
		// configured identity is tried.
		args = append(args, "-i", id, "-o", "IdentitiesOnly=yes")
	}
	if port := t.SettingString("ssh", "port"); port != "" {
		args = append(args, "-P", port)
	}
	args = append(args, fmt.Sprintf("%s@%s:%s", user, host, remotePath), path)
	res, err := runExternal(ctx, "scp", args, io.Discard, io.Discard)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("scp screenshot exit=%d", res.ExitCode)
	}
	return nil
}

// GUI drives Windows UI through PowerShell + UIA / SendKeys over SSH. Windows
// OpenSSH runs outside the logged-in desktop, so targets configured with
// ssh.guiSession: interactive route actions through a one-shot scheduled task
// bound to the current INTERACTIVE user.
//
// Kinds covered:
//   - screenshot — captures the desktop via System.Drawing.Bitmap; same path
//     as Screenshot() above, just routed through GUIAction.Path.
//   - click      — UIA InvokePattern on element matching AutomationId/Name
//   - click-text — UIA tree walk by Name substring, then Invoke
//   - type       — System.Windows.Forms.SendKeys (works in-session)
//   - hotkey     — SendKeys chord (cross-platform syntax translated)
//   - wait       — transport-side sleep
//   - observe    — focused window/element metadata as JSON
//   - tree       — top-N child UIA elements of the foreground window
//   - open-url   — Start-Process <url>
func (s *sshWindowsTransport) GUI(ctx context.Context, t target.Target, a GUIAction, stdout, stderr io.Writer) error {
	if a.Kind == "wait" {
		ms := extraInt(a.Extra, "milliseconds")
		if ms == 0 {
			ms = extraInt(a.Extra, "ms")
		}
		if ms < 0 {
			ms = 0
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(ms) * time.Millisecond):
		}
		return nil
	}
	if a.Kind == "screenshot" {
		return s.Screenshot(ctx, t, a.Path)
	}
	if a.Kind == "approve" {
		return s.approve(ctx, t, a)
	}
	script, err := winuiScript(a)
	if err != nil {
		return err
	}
	if strings.EqualFold(t.SettingString("ssh", "guiSession"), "interactive") {
		return s.runInteractiveGUI(ctx, t, a, script, stdout)
	}
	res, err := s.runPowerShell(ctx, t, script, stdout, stderr)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("ssh-windows gui %s exited %d", a.Kind, res.ExitCode)
	}
	return nil
}

func (s *sshWindowsTransport) runPowerShell(ctx context.Context, t target.Target, script string, stdout, stderr io.Writer) (Result, error) {
	enc := encodePowerShell("& { " + script + " }")
	sshArgs := append(winSSHDialArgs(t, false), "powershell -NoProfile -NonInteractive -EncodedCommand "+enc)
	var errb strings.Builder
	errWriter := io.MultiWriter(stderr, &errb)
	res, err := runExternal(ctx, "ssh", sshArgs, stdout, errWriter)
	if err != nil {
		return res, err
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(errb.String())
		if msg != "" {
			return res, fmt.Errorf("ssh-windows powershell exited %d: %s", res.ExitCode, msg)
		}
		return res, fmt.Errorf("ssh-windows powershell exited %d", res.ExitCode)
	}
	return res, nil
}

func (s *sshWindowsTransport) writeRemoteFile(ctx context.Context, t target.Target, path string, data []byte) error {
	const chunkSize = 4096
	encoded := base64.StdEncoding.EncodeToString(data)
	tmp := path + ".b64"
	for start := 0; start < len(encoded); start += chunkSize {
		end := start + chunkSize
		if end > len(encoded) {
			end = len(encoded)
		}
		cmdlet := "Add-Content"
		if start == 0 {
			cmdlet = "Set-Content"
		}
		script := fmt.Sprintf("%s -LiteralPath %s -Value %s -NoNewline",
			cmdlet, posixSingleQuote(tmp), posixSingleQuote(encoded[start:end]))
		if _, err := s.runPowerShell(ctx, t, script, io.Discard, io.Discard); err != nil {
			return err
		}
	}
	decode := fmt.Sprintf("[IO.File]::WriteAllBytes(%s,[Convert]::FromBase64String((Get-Content -Raw -LiteralPath %s))); Remove-Item -LiteralPath %s",
		posixSingleQuote(path), posixSingleQuote(tmp), posixSingleQuote(tmp))
	_, err := s.runPowerShell(ctx, t, decode, io.Discard, io.Discard)
	return err
}

func (s *sshWindowsTransport) removeRemoteFile(ctx context.Context, t target.Target, paths ...string) {
	if len(paths) == 0 {
		return
	}
	quoted := make([]string, 0, len(paths))
	for _, path := range paths {
		quoted = append(quoted, posixSingleQuote(path))
	}
	_, _ = s.runPowerShell(ctx, t,
		"Remove-Item -LiteralPath "+strings.Join(quoted, ",")+" -ErrorAction SilentlyContinue",
		io.Discard, io.Discard)
}

// runInteractiveGUI stages a payload through SSH, then executes it in the
// logged-in Windows user's desktop via Task Scheduler's INTERACTIVE principal.
func (s *sshWindowsTransport) runInteractiveGUI(ctx context.Context, t target.Target, a GUIAction, payload string, stdout io.Writer) error {
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	base := `C:\Users\Public\vmlab-gui-` + suffix
	scriptPath := base + ".ps1"
	taskPath := base + ".cmd"
	outPath := base + ".out"
	donePath := base + ".done"
	taskName := "vmlabGui-" + suffix

	wrapper := "$ErrorActionPreference='Stop'\r\n" +
		"try {\r\n  & {\r\n" + payload + "\r\n  } *> " + posixSingleQuote(outPath) + "\r\n" +
		"  'OK' | Set-Content -LiteralPath " + posixSingleQuote(donePath) + " -Encoding ascii\r\n" +
		"} catch {\r\n  \"ERR: $_\" | Out-File -FilePath " + posixSingleQuote(outPath) + " -Encoding utf8\r\n" +
		"  'ERR' | Set-Content -LiteralPath " + posixSingleQuote(donePath) + " -Encoding ascii\r\n}\r\n"
	taskCmd := `schtasks /create /tn ` + taskName +
		` /tr "powershell.exe -NoProfile -WindowStyle Hidden -ExecutionPolicy Bypass -File ` + scriptPath + `"` +
		` /sc once /st 23:59 /ru INTERACTIVE /it /f` + "\r\n" +
		`schtasks /run /tn ` + taskName + "\r\n"

	if err := s.writeRemoteFile(ctx, t, scriptPath, []byte(wrapper)); err != nil {
		return fmt.Errorf("ssh-windows gui %s: write script: %w", a.Kind, err)
	}
	if err := s.writeRemoteFile(ctx, t, taskPath, []byte(taskCmd)); err != nil {
		s.removeRemoteFile(context.Background(), t, scriptPath)
		return fmt.Errorf("ssh-windows gui %s: write task: %w", a.Kind, err)
	}
	defer func() {
		_, _ = s.runPowerShell(context.Background(), t,
			"schtasks /end /tn "+posixSingleQuote(taskName)+" 2>$null; schtasks /delete /tn "+posixSingleQuote(taskName)+" /f 2>$null; Remove-Item -LiteralPath "+
				strings.Join([]string{posixSingleQuote(scriptPath), posixSingleQuote(taskPath), posixSingleQuote(outPath), posixSingleQuote(donePath)}, ",")+
				" -ErrorAction SilentlyContinue",
			io.Discard, io.Discard)
	}()

	launch := "Remove-Item -LiteralPath " + posixSingleQuote(outPath) + "," + posixSingleQuote(donePath) +
		" -ErrorAction SilentlyContinue; cmd.exe /c " + posixSingleQuote(taskPath)
	if _, err := s.runPowerShell(ctx, t, launch, io.Discard, io.Discard); err != nil {
		return fmt.Errorf("ssh-windows gui %s: launch interactive task: %w", a.Kind, err)
	}

	timeout := 90 * time.Second
	switch a.Kind {
	case "click", "click-text", "observe", "tree":
		// Third-party UIA providers, notably WebView2, can block inside
		// FindFirst/FindAll. Bound those actions and terminate their task.
		timeout = 15 * time.Second
	}
	if ms := extraInt(a.Extra, "timeoutMs"); ms > 0 {
		timeout = time.Duration(ms) * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for {
		if time.Now().After(deadline) {
			return fmt.Errorf("ssh-windows gui %s: interactive task did not complete within %s; ensure a user is logged in", a.Kind, timeout)
		}
		var status strings.Builder
		_, err := s.runPowerShell(ctx, t,
			"if (Test-Path -LiteralPath "+posixSingleQuote(donePath)+") { Get-Content -LiteralPath "+posixSingleQuote(donePath)+" -Raw }",
			&status, io.Discard)
		if err != nil {
			return fmt.Errorf("ssh-windows gui %s: poll: %w", a.Kind, err)
		}
		if strings.TrimSpace(status.String()) != "" {
			var out strings.Builder
			_, err = s.runPowerShell(ctx, t,
				"if (Test-Path -LiteralPath "+posixSingleQuote(outPath)+") { Get-Content -LiteralPath "+posixSingleQuote(outPath)+" -Raw }",
				&out, io.Discard)
			if err != nil {
				return fmt.Errorf("ssh-windows gui %s: read output: %w", a.Kind, err)
			}
			if strings.HasPrefix(strings.TrimSpace(status.String()), "ERR") {
				return fmt.Errorf("ssh-windows gui %s failed in desktop: %s", a.Kind, strings.TrimSpace(out.String()))
			}
			if out.Len() > 0 {
				_, _ = io.WriteString(stdout, out.String())
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(700 * time.Millisecond):
		}
	}
}

// approve polls for a consent dialog and clicks the first matching button via
// UIA Name-substring match. Same shape as guiport's approve — deny labels
// checked before allow so an explicit refuse beats a generic Allow. The
// per-attempt invocation is the existing click-text path, so this benefits
// from all the UIA wiring (window walk, InvokePattern, error reporting).
//
// Limitations: UAC consent (secure desktop) is unreachable here by design.
// For elevation, pre-bootstrap a SYSTEM scheduled task on the target so the
// elevated process never has to prompt.
func (s *sshWindowsTransport) approve(ctx context.Context, t target.Target, a GUIAction) error {
	allow := extraStringSlice(a.Extra, "allow")
	if len(allow) == 0 {
		allow = []string{"Allow access", "Allow", "Yes", "OK", "Continue", "Accept", "Trust"}
	}
	deny := extraStringSlice(a.Extra, "deny")

	timeout := 10 * time.Second
	if str := extraString(a.Extra, "timeout"); str != "" {
		if d, err := time.ParseDuration(str); err == nil {
			timeout = d
		}
	}
	deadline := time.Now().Add(timeout)
	delay := 400 * time.Millisecond
	for {
		for _, label := range deny {
			if s.tryClickText(ctx, t, label) {
				return nil
			}
		}
		for _, label := range allow {
			if s.tryClickText(ctx, t, label) {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("ssh-windows approve: no matching dialog within %s (allow=%v deny=%v)", timeout, allow, deny)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// tryClickText invokes the existing click-text GUI path silently. UIA click-
// text returns non-zero when no button matches, which is the polling signal.
func (s *sshWindowsTransport) tryClickText(ctx context.Context, t target.Target, label string) bool {
	err := s.GUI(ctx, t, GUIAction{Kind: "click-text", Text: label}, io.Discard, io.Discard)
	return err == nil
}

// winShell returns the configured Windows-side shell choice.
func winShell(t target.Target) string {
	s := strings.ToLower(strings.TrimSpace(t.SettingString("ssh", "shell")))
	switch s {
	case "pwsh", "powershell", "cmd", "none":
		return s
	}
	return "pwsh"
}

func winSSHUser(t target.Target) string {
	if u := t.SettingString("ssh", "user"); u != "" {
		return u
	}
	return "Administrator"
}

func winSSHStrict(t target.Target) string {
	if s := t.SettingString("ssh", "strictHost"); s != "" {
		return s
	}
	return "yes"
}

// winSSHDialArgs builds the common ssh CLI prefix. `interactive` flips
// RequestTTY to "yes" for `vmlab shell`.
func winSSHDialArgs(t target.Target, interactive bool) []string {
	host := t.SettingString("ssh", "host")
	tty := "no"
	if interactive {
		tty = "yes"
	}
	args := []string{
		"-o", "ConnectTimeout=10",
		"-o", "BatchMode=yes",
		"-o", "RequestTTY=" + tty,
		"-o", "StrictHostKeyChecking=" + winSSHStrict(t),
	}
	args = append(args, sshMultiplexArgs(t)...)
	if kh := t.SettingString("ssh", "knownHosts"); kh != "" {
		args = append(args, "-o", "UserKnownHostsFile="+kh)
	}
	if id := t.SettingString("ssh", "identity"); id != "" {
		args = append(args, "-i", id, "-o", "IdentitiesOnly=yes")
	}
	if port := t.SettingString("ssh", "port"); port != "" {
		args = append(args, "-p", port)
	}
	args = append(args, fmt.Sprintf("%s@%s", winSSHUser(t), host), "--")
	return args
}

// winSSHArgs returns argv for `ssh … <remote-command>` where the remote
// command is shaped per the chosen Windows shell.
func winSSHArgs(t target.Target, cmd []string) ([]string, error) {
	if len(cmd) == 0 {
		return nil, fmt.Errorf("ssh-windows: empty command")
	}
	args := winSSHDialArgs(t, false)
	remote, err := winRemoteCommand(t, cmd)
	if err != nil {
		return nil, err
	}
	return append(args, remote), nil
}

// winRemoteCommand renders cmd into a single string the remote sshd will hand
// to its default shell (cmd.exe on Windows, unless the user changed it). The
// shape depends on the configured ssh.shell.
func winRemoteCommand(t target.Target, cmd []string) (string, error) {
	switch winShell(t) {
	case "pwsh", "powershell":
		// Build a PowerShell pipeline `& 'arg0' 'arg1' …`, then ship it via
		// -EncodedCommand so neither cmd.exe (the default sshd shell) nor
		// PowerShell itself re-parses anything.
		bin := "pwsh"
		if winShell(t) == "powershell" {
			bin = "powershell"
		}
		ps, err := powershellInvocation(cmd)
		if err != nil {
			return "", err
		}
		enc := encodePowerShell(ps)
		return fmt.Sprintf("%s -NoProfile -NonInteractive -EncodedCommand %s", bin, enc), nil
	case "cmd":
		// Best-effort cmd.exe quoting: wrap each arg in double quotes and
		// double-up embedded double quotes. The remote sshd already hands us
		// to cmd.exe, so we just supply the joined args.
		quoted := make([]string, 0, len(cmd))
		for _, a := range cmd {
			quoted = append(quoted, cmdQuote(a))
		}
		return strings.Join(quoted, " "), nil
	case "none":
		return strings.Join(cmd, " "), nil
	}
	return "", fmt.Errorf("ssh-windows: unknown shell")
}

// powershellInvocation returns a PowerShell command line that invokes cmd[0]
// with cmd[1:] as literal positional arguments. Uses `&` (the call operator)
// so cmd[0] may include a path with spaces.
func powershellInvocation(cmd []string) (string, error) {
	parts := make([]string, 0, len(cmd))
	for i, a := range cmd {
		parts = append(parts, psSingleQuote(a))
		_ = i
	}
	// `& 'foo.exe' 'arg1' 'arg2'` is the canonical pattern. The first &
	// turns the leading string into a callable.
	return "& " + strings.Join(parts, " "), nil
}

// psSingleQuote wraps s in PowerShell single quotes. Inside single-quoted
// strings PowerShell only treats `'` specially, escaped by doubling.
func psSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// encodePowerShell encodes a PowerShell command string as UTF-16LE base64,
// the format `-EncodedCommand` requires.
func encodePowerShell(ps string) string {
	utf := utf16.Encode([]rune(ps))
	buf := make([]byte, 0, len(utf)*2)
	for _, r := range utf {
		buf = append(buf, byte(r), byte(r>>8))
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// cmdQuote does best-effort cmd.exe argument quoting: wrap in double quotes
// and escape embedded `"` as `\"`. Trailing backslashes inside a quoted
// argument need doubling per the standard CRT parsing rules.
func cmdQuote(s string) string {
	if s == "" {
		return `""`
	}
	// cmd.exe only treats `\` as special when it sits next to `"` inside a
	// quoted token. A bare backslash (e.g. C:\Foo\bar) is verbatim and does
	// not require quoting on its own.
	if !strings.ContainsAny(s, ` "&<>|^`) {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	backslashes := 0
	for _, r := range s {
		switch r {
		case '\\':
			backslashes++
		case '"':
			// each pending backslash doubles, plus one for the escaped quote
			b.WriteString(strings.Repeat(`\`, backslashes*2+1))
			b.WriteByte('"')
			backslashes = 0
		default:
			if backslashes > 0 {
				b.WriteString(strings.Repeat(`\`, backslashes))
				backslashes = 0
			}
			b.WriteRune(r)
		}
	}
	if backslashes > 0 {
		b.WriteString(strings.Repeat(`\`, backslashes*2))
	}
	b.WriteByte('"')
	return b.String()
}

// elevatedPayload bundles the inbox script body, the per-call outbox path
// (where the SYSTEM task writes captured stdout/stderr/exit), and a stable
// outboxJSON expression used inside the inbox script to point at the same
// file. Two values so the inbox script can embed the path verbatim while
// the host-side stage script uses the PowerShell-quoted form.
type elevatedPayload struct {
	scriptBody string // the body the SYSTEM task runs
	outboxPath string // raw path; the host stage script quotes this
	outboxJSON string // already-quoted path for embedding in PowerShell
}

// winElevatedPayload composes the script the scheduled task will run. It
// invokes the caller's command, captures stdout/stderr/exit-code, and
// writes them as a small machine-readable record to outboxPath. The host
// polls for that file and parses it via parseElevatedOutbox.
//
// Command shape: the caller's argv (e.g. ["powershell.exe","-Command","ls"])
// is invoked as-is via the call operator (`& <exe> <args...>`). We do not
// re-quote each arg — they're already in the form winSSHArgs would have
// shipped, and the round-trip is local to the task.
func winElevatedPayload(cmd []string) elevatedPayload {
	id := fmt.Sprintf("%d-%d", time.Now().UnixNano(), len(cmd))
	outbox := "C:\\ProgramData\\vmlab\\outbox\\" + id + ".out"
	// Build PowerShell argv literally: ($args -as [string[]]) keeps the call
	// operator happy when the array has more than one element.
	var argList strings.Builder
	for i, a := range cmd {
		if i > 0 {
			argList.WriteString(",")
		}
		argList.WriteString(posixSingleQuote(a))
	}
	body := fmt.Sprintf(`$argv = @(%s)
$outbox = %s
$tmpOut = [System.IO.Path]::GetTempFileName()
$tmpErr = [System.IO.Path]::GetTempFileName()
$proc = Start-Process -FilePath $argv[0] -ArgumentList ($argv | Select-Object -Skip 1) -NoNewWindow -PassThru -Wait -RedirectStandardOutput $tmpOut -RedirectStandardError $tmpErr
$ec = $proc.ExitCode
$out = Get-Content -Raw -Path $tmpOut -ErrorAction SilentlyContinue
$err = Get-Content -Raw -Path $tmpErr -ErrorAction SilentlyContinue
Remove-Item $tmpOut, $tmpErr -ErrorAction SilentlyContinue
$payload = @{ exitCode = $ec; stdout = $out; stderr = $err } | ConvertTo-Json -Compress
Set-Content -Path $outbox -Value $payload -Encoding UTF8`, argList.String(), posixSingleQuote(outbox))
	return elevatedPayload{scriptBody: body, outboxPath: outbox, outboxJSON: posixSingleQuote(outbox)}
}

// parseElevatedOutbox reads the JSON the SYSTEM task wrote and projects
// stdout / stderr / exit-code onto the caller's writers + Result.
func parseElevatedOutbox(raw []byte, stdout, stderr io.Writer) (Result, error) {
	// The outbox is a single-line JSON object. Trim a UTF-8 BOM defensively
	// — PowerShell 5.1 still occasionally emits one.
	text := strings.TrimSpace(strings.TrimPrefix(string(raw), "\xef\xbb\xbf"))
	if text == "" {
		return Result{}, fmt.Errorf("ssh-windows elevated: empty outbox")
	}
	var rec struct {
		ExitCode int    `json:"exitCode"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}
	if err := json.Unmarshal([]byte(text), &rec); err != nil {
		return Result{}, fmt.Errorf("ssh-windows elevated: parse outbox: %w (raw=%q)", err, text)
	}
	if stdout != nil && rec.Stdout != "" {
		_, _ = io.WriteString(stdout, rec.Stdout)
	}
	if stderr != nil && rec.Stderr != "" {
		_, _ = io.WriteString(stderr, rec.Stderr)
	}
	return Result{ExitCode: rec.ExitCode}, nil
}
