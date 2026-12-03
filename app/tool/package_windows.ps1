# Packs a built Windows runner folder (flutter build windows --release:
# build\windows\<x64|arm64>\runner\Release) into the Hook App's release zip:
# one top folder "Shinphony Hook" holding the runner files, the layout
# `app install` unpacks. Entries are sorted, use "/" and one fixed time, so the
# same folder always gives the same zip.
#   powershell -NoProfile -ExecutionPolicy Bypass -File tool\package_windows.ps1 <runner-folder> <zip>
param([string]$Runner, [string]$Zip)
$ErrorActionPreference = 'Stop'
function Fail([string]$m) { [Console]::Error.WriteLine("package failed: $m"); exit 1 }
if (-not $Runner -or -not $Zip) { [Console]::Error.WriteLine('usage: package_windows.ps1 <runner-folder> <zip>'); exit 2 }

$top = 'Shinphony Hook'
if (-not (Test-Path -LiteralPath (Join-Path $Runner 'shinphony_hook_app.exe') -PathType Leaf)) { Fail "no shinphony_hook_app.exe in $Runner" }
$zipPath = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Zip)
if (Test-Path -LiteralPath $zipPath) { Fail "zip exists: $zipPath" }
$root = (Resolve-Path -LiteralPath $Runner).ProviderPath.TrimEnd('\')

$items = Get-ChildItem -LiteralPath $root -Recurse -Force
if (@($items | Where-Object { $_.Attributes -band [IO.FileAttributes]::ReparsePoint }).Count -gt 0) { Fail 'the runner folder holds links' }
$names = [string[]]@($items | Where-Object { -not $_.PSIsContainer } | ForEach-Object { $_.FullName.Substring($root.Length + 1).Replace('\', '/') })
[Array]::Sort($names, [StringComparer]::Ordinal)

Add-Type -AssemblyName System.IO.Compression
$stamp = New-Object DateTimeOffset(2000, 1, 1, 0, 0, 0, [TimeSpan]::Zero)
$fs = [IO.File]::Open($zipPath, [IO.FileMode]::CreateNew)
$ok = $false
try {
  $za = New-Object IO.Compression.ZipArchive($fs, [IO.Compression.ZipArchiveMode]::Create)
  try {
    foreach ($n in $names) {
      $e = $za.CreateEntry("$top/$n", [IO.Compression.CompressionLevel]::Optimal)
      $e.LastWriteTime = $stamp
      $dst = $e.Open()
      $src = [IO.File]::OpenRead((Join-Path $root $n.Replace('/', '\')))
      try { $src.CopyTo($dst) } finally { $src.Dispose(); $dst.Dispose() }
    }
  } finally { $za.Dispose() }
  $ok = $true
} finally {
  $fs.Dispose()
  if (-not $ok) { Remove-Item -LiteralPath $zipPath -Force -ErrorAction SilentlyContinue }
}
Write-Output $zipPath
