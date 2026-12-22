# SPDX-License-Identifier: MPL-2.0
# The self-test's hands on Windows: runs in the desktop session (windows.py
# starts it with a scheduled task), takes one JSON command per connection on
# 127.0.0.1, and controls only the 1loop whose exe it started.
param([int]$port, [string]$exe)
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
Add-Type @"
using System; using System.Runtime.InteropServices;
public class U {
 [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
 [DllImport("user32.dll")] public static extern void mouse_event(int f, int x, int y, int d, int e);
 [DllImport("user32.dll")] public static extern void keybd_event(byte vk, byte scan, int f, int e);
 [DllImport("user32.dll")] public static extern uint MapVirtualKey(uint c, uint t);
 [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern short VkKeyScan(char c);
 [DllImport("user32.dll")] public static extern bool SetProcessDPIAware();
 [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
 [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
 [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr h, int c);
 [DllImport("user32.dll")] public static extern bool IsIconic(IntPtr h);
 [DllImport("user32.dll")] public static extern bool IsZoomed(IntPtr h);
 [DllImport("user32.dll")] public static extern bool MoveWindow(IntPtr h, int x, int y, int w, int hh, bool r);
 [StructLayout(LayoutKind.Sequential)] public struct R { public int l, t, r, b; }
 [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out R r);
 delegate bool Each(IntPtr h, IntPtr l);
 [DllImport("user32.dll")] static extern bool EnumWindows(Each f, IntPtr l);
 [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
 [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetClassName(IntPtr h, System.Text.StringBuilder s, int n);
 [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetWindowText(IntPtr h, System.Text.StringBuilder s, int n);
 public static string[] Windows(string wanted) { var found = new System.Collections.Generic.List<string>(); EnumWindows((h, l) => { var c = new System.Text.StringBuilder(200); GetClassName(h, c, 200);
   if (IsWindowVisible(h) && Array.IndexOf(wanted.Split(','), c.ToString()) >= 0) { var t = new System.Text.StringBuilder(300); GetWindowText(h, t, 300); found.Add(t.ToString()); } return true; }, IntPtr.Zero); return found.ToArray(); }
 [StructLayout(LayoutKind.Sequential)] public struct K { public ushort vk, scan; public uint flags, time; public IntPtr extra; }
 [StructLayout(LayoutKind.Explicit, Size=40)] public struct I { [FieldOffset(0)] public uint type; [FieldOffset(8)] public K k; }
 [DllImport("user32.dll")] public static extern uint SendInput(uint n, I[] i, int size);
 public static void Text(string s) { foreach (char c in s) { for (uint up = 0; up < 2; up++) {
   I i = new I(); i.type = 1; i.k.scan = c; i.k.flags = 4 | (up * 2); SendInput(1, new I[]{i}, 40); } System.Threading.Thread.Sleep(12); } } }
"@
[U]::SetProcessDPIAware() | Out-Null
$listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, $port); $listener.Start()
# 1loop starts itself again with Mesa on a PC without OpenGL: found by its exe.
function App { Get-Process 1loop -EA 0 | ? { $_.Path -eq $exe } | sort { $_.MainWindowHandle -ne 0 } -Descending | select -First 1 }
function Handle { $a = App; if (-not $a) { throw "1loop is not running" }; if ($a.MainWindowHandle -ne 0) { $script:last = $a.MainWindowHandle }; $script:last }
function Rect { $r = New-Object U+R; [U]::GetWindowRect((Handle), [ref]$r) | Out-Null; $r }
function Key($vk, $up) { $ext = $(if ($vk -in 33..46) {1} else {0}); [U]::keybd_event([byte]$vk, [byte][U]::MapVirtualKey($vk, 0), $ext + $(if ($up) {2} else {0}), 0) }
function Png($x, $y, $w, $h) { $b = New-Object Drawing.Bitmap $w, $h; $g = [Drawing.Graphics]::FromImage($b); $g.CopyFromScreen($x, $y, 0, 0, $b.Size)
  $m = New-Object IO.MemoryStream; $b.Save($m, [Drawing.Imaging.ImageFormat]::Png); $g.Dispose(); $b.Dispose(); [Convert]::ToBase64String($m.ToArray()) }
function Launch($c) { foreach ($p in $c.env.PSObject.Properties) { Set-Item "Env:$($p.Name)" $p.Value }; Start-Process $exe -ArgumentList "-dev" -WorkingDirectory $c.dir -RedirectStandardError $c.log -PassThru }
$deadline = (Get-Date).AddMinutes(30); $on = $true
while ($on -and (Get-Date) -lt $deadline) {
  if (-not $listener.Pending()) { Start-Sleep -m 30; continue }
  $client = $listener.AcceptTcpClient(); $stream = $client.GetStream(); $reader = New-Object IO.StreamReader($stream); $out = @{ ok = $true }
  try {
    $c = $reader.ReadLine() | ConvertFrom-Json
    switch ($c.do) {
      "ping" { }
      "start" { $script:first = Launch $c }
      "second" { $p = Launch $c; $out.ended = $p.WaitForExit(20000); if (-not $out.ended) { $p.Kill() } }
      "window" { $a = App; $out.running = [bool]$a; $out.handle = $(if ($a) { [int64]$a.MainWindowHandle } else { 0 })
        if ($out.handle) { $r = Rect; $out.w = $r.r - $r.l; $out.h = $r.b - $r.t; $out.iconic = [U]::IsIconic((Handle)); $out.zoomed = [U]::IsZoomed((Handle)); $out.front = ([U]::GetForegroundWindow() -eq (Handle)) } }
      "move" { [U]::MoveWindow((Handle), $c.x, $c.y, $c.w, $c.h, $true) | Out-Null }
      "show" { [U]::ShowWindow((Handle), $c.how) | Out-Null; if ($c.how -ne 6) { [U]::keybd_event(18,0,0,0); [U]::SetForegroundWindow((Handle)) | Out-Null; [U]::keybd_event(18,0,2,0) } }
      "click" { $r = Rect; [U]::SetCursorPos($r.l + $c.x, $r.t + $c.y) | Out-Null; Start-Sleep -m 150; $d = $(if ($c.button -eq 3) {8} else {2})
        for ($i = 0; $i -lt $c.count; $i++) { [U]::mouse_event($d,0,0,0,0); Start-Sleep -m 40; [U]::mouse_event($d*2,0,0,0,0); Start-Sleep -m 60 } }
      "keys" { # a character is typed as on this PC's keyboard layout, with Shift when it needs it
        $c.vk = @(foreach ($k in $c.vk) { if ($k -is [string]) { $scan = [U]::VkKeyScan([char]$k); if ($scan -band 0x100) { 16 }; $scan -band 0xFF } else { $k } }) | select -Unique
        foreach ($k in $c.vk) { Key $k $false }; Start-Sleep -m 40; $v = @($c.vk); [array]::Reverse($v); foreach ($k in $v) { Key $k $true } }
      "type" { [U]::Text($c.text) }
      "copied" { $out.text = [Windows.Forms.Clipboard]::GetText() }
      "picture" { [Windows.Forms.Clipboard]::SetImage([Drawing.Image]::FromStream((New-Object IO.MemoryStream(,[Convert]::FromBase64String($c.png))))) }
      "shot" { $r = Rect; $out.png = Png $r.l $r.t ($r.r-$r.l) ($r.b-$r.t) }
      "screen" { $s = [Windows.Forms.Screen]::PrimaryScreen.Bounds; $out.png = Png 0 0 $s.Width $s.Height }
      "read" { if (Test-Path -LiteralPath $c.path) { $f = [IO.File]::Open($c.path, 'Open', 'Read', 'ReadWrite, Delete'); $m = New-Object IO.MemoryStream; $f.CopyTo($m); $f.Close(); $out.data = [Convert]::ToBase64String($m.ToArray()) } }
      "children" { $out.lines = @(Get-CimInstance Win32_Process | ? { $_.CommandLine -and $_.CommandLine.Contains($c.text) } | % CommandLine) }
      "windows" { $out.titles = [U]::Windows($c.classes) } # the visible ones of these classes
      "ended" { $end = (Get-Date).AddSeconds($c.timeout); while ((App) -and (Get-Date) -lt $end) { Start-Sleep -m 100 }; $out.ended = -not (App) }
      "bye" { $a = App; if ($a) { $a.CloseMainWindow() | Out-Null; if (-not $a.WaitForExit(8000)) { $a.Kill() } }; $on = $false }
    }
  } catch { $out = @{ ok = $false; error = "$_" } }
  $bytes = [Text.Encoding]::UTF8.GetBytes(($out | ConvertTo-Json -Compress) + "`n")
  try { $stream.Write($bytes, 0, $bytes.Length) } catch { }; $client.Close()
}
$listener.Stop()
