//go:build windows

package system

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// uiaTimeout bounds one enumeration. PowerShell start-up plus the
// Add-Type compile is the slow part on a cold laptop; the tree walk
// itself is capped (200 collected / 8000 visited) inside the script.
// On timeout the caller falls back to vision targeting.
const uiaTimeout = 5 * time.Second

// uiaScript is FIXED: no user input is ever interpolated into it (the
// only variable input, Orbital's own PID to exclude, arrives via the
// environment and is parsed as an integer). It enumerates the
// foreground window's UIA descendants (control view, depth-first =
// tree order), keeps enabled, on-screen clickable elements with real
// bounds, and prints them as one compressed JSON array.
//
// Notes:
//   - If the foreground window belongs to Orbital itself, it prints []
//     so Orbital never targets its own UI; the caller refocuses the
//     target app or falls back to vision. (The pill is a browser child
//     process, so callers must still avoid matching while Orbital's
//     pill is foreground.)
//   - Disabled elements are skipped: a number badge on a greyed-out
//     button would promise a click that does nothing.
const uiaScript = `
$ErrorActionPreference = 'Stop'
try {
  [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
  Add-Type -AssemblyName UIAutomationClient
  Add-Type -AssemblyName UIAutomationTypes
  Add-Type -TypeDefinition 'using System; using System.Runtime.InteropServices; public static class OrbitalFg { [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow(); [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint pid); }'
  $hwnd = [OrbitalFg]::GetForegroundWindow()
  if ($hwnd -eq [IntPtr]::Zero) { Write-Output '[]'; exit 0 }
  $fgPid = [uint32]0
  [void][OrbitalFg]::GetWindowThreadProcessId($hwnd, [ref]$fgPid)
  $excludePid = 0
  if ([int]::TryParse($env:ORBITAL_UIA_EXCLUDE_PID, [ref]$excludePid) -and $excludePid -gt 0 -and $fgPid -eq $excludePid) {
    Write-Output '[]'; exit 0
  }
  $root = [System.Windows.Automation.AutomationElement]::FromHandle($hwnd)
  if ($null -eq $root) { Write-Output '[]'; exit 0 }
  $clickable = @('Button','MenuItem','TabItem','Hyperlink','CheckBox','RadioButton','Edit','ComboBox','ListItem')
  $items = New-Object System.Collections.Generic.List[object]
  $walker = [System.Windows.Automation.TreeWalker]::ControlViewWalker
  $stack = New-Object System.Collections.Generic.Stack[object]
  $stack.Push(@($root, 0))
  $visited = 0
  while ($stack.Count -gt 0 -and $items.Count -lt 200 -and $visited -lt 8000) {
    $entry = $stack.Pop()
    $el = $entry[0]
    $depth = [int]$entry[1]
    $visited++
    try {
      $cur = $el.Current
      $type = $cur.ControlType.ProgrammaticName -replace '^ControlType\.', ''
      if (($clickable -contains $type) -and $cur.IsEnabled -and (-not $cur.IsOffscreen)) {
        $r = $cur.BoundingRectangle
        if ($r.Width -gt 0 -and $r.Height -gt 0 -and
            (-not [double]::IsInfinity($r.X)) -and (-not [double]::IsInfinity($r.Y)) -and
            (-not [double]::IsNaN($r.X)) -and (-not [double]::IsNaN($r.Y))) {
          $pattern = $null
          $invoke = $el.TryGetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern, [ref]$pattern)
          $name = $cur.Name
          if ($null -eq $name) { $name = '' }
          $items.Add([ordered]@{
            name = [string]$name
            controlType = $type
            x = [int][Math]::Round($r.X)
            y = [int][Math]::Round($r.Y)
            w = [int][Math]::Round($r.Width)
            h = [int][Math]::Round($r.Height)
            invoke = [bool]$invoke
          })
        }
      }
    } catch { }
    if ($depth -lt 64) {
      try {
        $children = @()
        $child = $walker.GetFirstChild($el)
        while (($null -ne $child) -and ($children.Count -lt 4000)) {
          $children += $child
          $child = $walker.GetNextSibling($child)
        }
        for ($i = $children.Count - 1; $i -ge 0; $i--) {
          $stack.Push(@($children[$i], ($depth + 1)))
        }
      } catch { }
    }
  }
  ConvertTo-Json -InputObject @($items.ToArray()) -Compress -Depth 3
} catch {
  [Console]::Error.WriteLine($_.Exception.Message)
  exit 1
}
`

// ForegroundElements enumerates clickable elements of the foreground
// window via UI Automation. It returns an empty slice (not an error)
// when there is no foreground window or the foreground window is
// Orbital's own; errors mean enumeration itself failed and the caller
// should fall back to vision targeting.
func ForegroundElements() ([]UIElement, error) {
	ctx, cancel := context.WithTimeout(context.Background(), uiaTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-STA",
		"-WindowStyle", "Hidden", "-Command", uiaScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Env = append(cmd.Environ(),
		"ORBITAL_UIA_EXCLUDE_PID="+strconv.Itoa(os.Getpid()))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("system: UIA enumeration timed out after %s", uiaTimeout)
		}
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		if msg != "" {
			return nil, fmt.Errorf("system: UIA enumeration: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("system: UIA enumeration: %w", err)
	}
	return ParseElementsJSON(stdout.Bytes())
}

// focusedPasswordScript is FIXED (no user input): it asks UIA for
// the currently focused element and prints true only when that
// element is a password field (Current.IsPassword).
const focusedPasswordScript = `
$ErrorActionPreference = 'Stop'
try {
  [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
  Add-Type -AssemblyName UIAutomationClient
  Add-Type -AssemblyName UIAutomationTypes
  $el = [System.Windows.Automation.AutomationElement]::FocusedElement
  if ($null -eq $el) { Write-Output 'false'; exit 0 }
  Write-Output ([bool]$el.Current.IsPassword).ToString().ToLower()
} catch {
  Write-Output 'false'
}
`

// FocusedIsPassword reports whether the focused UI element is a
// password field (UIA IsPassword). Learning recording is suppressed
// while it is, so a command spoken/typed around a password prompt
// is never stored or shared. Probe failure returns false (the
// sensitive-text guards in learning still apply); the probe is
// time-bounded so it can never hang a reply.
func FocusedIsPassword() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-STA",
		"-WindowStyle", "Hidden", "-Command", focusedPasswordScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == "true"
}
