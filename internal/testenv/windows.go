// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"1loop/internal/sshmachine"
)

// windowsLink is a Windows machine over SSH, driven with the PowerShell
// every Windows has. Its scripts say what they did after a "1loop-" mark.
type windowsLink struct {
	machine *sshmachine.Machine
	base    string
	runs    atomic.Int64
}

// psQuote is a text for PowerShell, taken as it is.
func psQuote(text string) string {
	// PowerShell ends a quoted text at the typographic quotes too.
	return "'" + strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’", "‚", "‚‚", "‛", "‛‛").Replace(text) + "'"
}

// encoded is a script as powershell -EncodedCommand takes it: base64 of
// UTF-16, safe through whatever shell the SSH server starts.
func encoded(script string) string {
	units := utf16.Encode([]rune(script))
	data := make([]byte, 0, 2*len(units))
	for _, unit := range units {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}
	return "powershell -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(data)
}

const psStart = "$ProgressPreference='SilentlyContinue'; [Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)\n"

func (windows *windowsLink) script(ctx context.Context, text string) (string, error) {
	var out lockedBuffer
	wait, err := windows.machine.Exec(ctx, encoded(psStart+text), strings.NewReader(""), &out, &out)
	if err != nil {
		return "", err
	}
	_, err = wait()
	return strings.TrimSpace(out.String()), err
}

func (windows *windowsLink) connect(ctx context.Context) (string, error) {
	out, err := windows.script(ctx, `$b = Join-Path $env:USERPROFILE '.1loop-tests'
[void](New-Item -ItemType Directory -Force -Path $b)
if (Test-Path -LiteralPath $b) { "1loop-base $b" }`)
	base, ok := answer(out, "1loop-base ")
	if !ok {
		return "", failure("PowerShell did not answer", out, errOr(err, "no answer"))
	}
	if windows.base != base {
		windows.base = base
	}
	return "Windows", nil
}

func (windows *windowsLink) folder(turn string) string { return windows.base + `\` + turn }

const psHolder = `
function Holder { $o = Get-Content -LiteralPath "$d\owner" -ErrorAction SilentlyContinue; $c = Get-Content -LiteralPath "$d\beat" -ErrorAction SilentlyContinue; "$o|$c" }
`

func (windows *windowsLink) lock(ctx context.Context, me, stale string) (string, error) {
	out, err := windows.script(ctx, "$b="+psQuote(windows.base)+"; $me="+psQuote(me)+"; $stale="+psQuote(stale)+"; $d=\"$b\\lock\""+psHolder+`
if ($stale -and (Holder) -eq $stale) {
  $gone = "$b\gone-$PID"
  try { [IO.Directory]::Move($d, $gone); Remove-Item -LiteralPath $gone -Recurse -Force } catch {}
}
try { [void](New-Item -ItemType Directory -Path $d -ErrorAction Stop); $made = $true } catch { $made = $false }
if ($made) {
  [IO.File]::WriteAllText("$d\owner", $me); [IO.File]::WriteAllText("$d\beat", '0'); '1loop-taken'
} elseif ((Get-Content -LiteralPath "$d\owner" -ErrorAction SilentlyContinue) -eq $me) { '1loop-taken' }
elseif (Test-Path -LiteralPath $d) { "1loop-held $(Holder)" }`)
	if _, ok := answer(out, "1loop-taken"); ok {
		return "", nil
	}
	if holder, ok := answer(out, "1loop-held "); ok {
		return holder, nil
	}
	return "", failure("Its lock could not be taken", out, errOr(err, "no answer"))
}

// beat goes over SFTP: starting PowerShell every 30 seconds would load a
// small VM.
func (windows *windowsLink) beat(ctx context.Context, me string, count int) (bool, error) {
	owner, err := windows.machine.ReadPrefix(ctx, sftpPath(windows.base+`\lock\owner`), 4096)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if strings.TrimSpace(string(owner)) != me {
		return false, nil
	}
	return true, windows.machine.WriteFile(ctx, sftpPath(windows.base+`\lock\beat`), []byte(fmt.Sprint(count)), false)
}

func (windows *windowsLink) unlock(ctx context.Context, me string) error {
	out, err := windows.script(ctx, "$d="+psQuote(windows.base+`\lock`)+"; $me="+psQuote(me)+`
if ((Get-Content -LiteralPath "$d\owner" -ErrorAction SilentlyContinue) -eq $me) { Remove-Item -LiteralPath $d -Recurse -Force }
'1loop-free'`)
	if _, ok := answer(out, "1loop-free"); ok {
		return nil
	}
	return failure("Its lock could not be given back", out, errOr(err, "no answer"))
}

func (windows *windowsLink) prepare(ctx context.Context, turn string) ([]string, error) {
	out, err := windows.script(ctx, "$d="+psQuote(windows.folder(turn))+`
[void](New-Item -ItemType Directory -Force -Path $d)
if (Test-Path -LiteralPath $d) { '1loop-ready' }`)
	if _, ok := answer(out, "1loop-ready"); !ok {
		return nil, failure("The turn's folder could not be made", out, errOr(err, "no answer"))
	}
	return nil, nil
}

// start writes the command as a script of the turn's folder and runs that:
// a command line has a length limit, and the script's path marks what it
// starts.
func (windows *windowsLink) start(ctx context.Context, turn, command string, stdout, stderr io.Writer) (func() (int, error), error) {
	folder := windows.folder(turn)
	name := fmt.Sprintf(`%s\.run-%d.ps1`, folder, windows.runs.Add(1))
	text := "\ufeff" + psStart + "$env:" + turnVariable + "=" + psQuote(turn) + "\nSet-Location -LiteralPath " + psQuote(folder) +
		"\n$global:LASTEXITCODE = 0\n& {\n" + command + "\n}\nif (-not $? -and $LASTEXITCODE -eq 0) { exit 1 }\nexit $LASTEXITCODE\n"
	file, err := os.CreateTemp("", "1loop-run-*.ps1")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(text)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if err := windows.machine.Put(ctx, file.Name(), sftpPath(name)); err != nil {
		return nil, err
	}
	wait, err := windows.machine.Exec(ctx, `powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "`+name+`"`, strings.NewReader(""), stdout, stderr)
	if err != nil {
		return nil, err
	}
	// Closing the session leaves the programs running: they are stopped by
	// the script's name.
	stop := context.AfterFunc(ctx, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = windows.script(ctx, `Get-CimInstance Win32_Process | Where-Object { $_.ProcessId -ne $PID -and "$($_.CommandLine)".Contains(`+psQuote(filepath.Base(strings.ReplaceAll(name, `\`, "/")))+`) -and "$($_.CommandLine)".Contains(`+psQuote(turn)+`) } | ForEach-Object { taskkill /T /F /PID $_.ProcessId }`)
	})
	return func() (int, error) {
		code, err := wait()
		stop()
		return code, err
	}, nil
}

func (windows *windowsLink) put(ctx context.Context, local, remote string) error {
	return windows.machine.Put(ctx, local, sftpPath(remote))
}

func (windows *windowsLink) get(ctx context.Context, remote, local string) error {
	return windows.machine.Get(ctx, sftpPath(remote), local)
}

// clean ends the scheduled tasks named after the turn, the programs started
// from its folder with what they started, then deletes the folder.
func (windows *windowsLink) clean(ctx context.Context, turn string, _ []string) error {
	out, err := windows.script(ctx, "$ErrorActionPreference='SilentlyContinue'; $id="+psQuote(turn)+"; $d="+psQuote(windows.folder(turn))+`
Get-ScheduledTask -TaskName "$id*" | ForEach-Object { Stop-ScheduledTask -InputObject $_; Unregister-ScheduledTask -InputObject $_ -Confirm:$false }
foreach ($try in 1..5) {
  Get-CimInstance Win32_Process | Where-Object { $_.ProcessId -ne $PID -and "$($_.ExecutablePath) $($_.CommandLine)".Contains($id) } |
    ForEach-Object { taskkill /T /F /PID $_.ProcessId *>$null }
  if (-not (Test-Path -LiteralPath $d)) { break }
  cmd /c rd /s /q "$d" 2>$null
  if (Test-Path -LiteralPath $d) { Start-Sleep 2 }
}
if (Test-Path -LiteralPath $d) { "1loop-left the turn's folder" } elseif (Get-ScheduledTask -TaskName "$id*") { '1loop-left scheduled tasks' } else { '1loop-clean' }`)
	if _, ok := answer(out, "1loop-clean"); ok {
		return nil
	}
	if left, ok := answer(out, "1loop-left"); ok {
		return fmt.Errorf("this could not be deleted: %s", left)
	}
	return failure("It could not be cleaned", out, errOr(err, "no answer"))
}

func (windows *windowsLink) close() {}
