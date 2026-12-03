# Checks a Windows Hook App release zip the way the release verifies it:
#   - every entry under one top folder "Shinphony Hook/", none escaping it;
#   - shinphony_hook_app.exe and flutter_windows.dll in that folder;
#   - optional: the zip's sha256, the exe's PE machine (-Arch amd64|arm64) and
#     its VERSIONINFO ProductVersion (-Version <short>+<build>).
#   powershell -NoProfile -ExecutionPolicy Bypass -File tool\verify_windows_release.ps1 <zip> [-Sha256 <hex>] [-Arch <arch>] [-Version <v>]
param([string]$Zip, [string]$Sha256, [string]$Arch, [string]$Version)
$ErrorActionPreference = 'Stop'
function Fail([string]$m) { [Console]::Error.WriteLine("verify failed: $m"); exit 1 }
if (-not $Zip) { [Console]::Error.WriteLine('usage: verify_windows_release.ps1 <zip> [-Sha256 <hex>] [-Arch amd64|arm64] [-Version <short>+<build>]'); exit 2 }
if (-not (Test-Path -LiteralPath $Zip -PathType Leaf)) { Fail "no such zip: $Zip" }
$machines = @{ amd64 = 0x8664; arm64 = 0xAA64 }
if ($Arch -and -not $machines.ContainsKey($Arch)) { Fail "unknown arch '$Arch' (amd64 or arm64)" }

$sha = (Get-FileHash -Algorithm SHA256 -LiteralPath $Zip).Hash.ToLowerInvariant()
if ($Sha256 -and $sha -ne $Sha256.ToLowerInvariant()) { Fail "sha256 is $sha, want $Sha256" }

Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem
$top = 'Shinphony Hook/'
$exeName = "${top}shinphony_hook_app.exe"
$tmp = $null
$z = [IO.Compression.ZipFile]::OpenRead((Resolve-Path -LiteralPath $Zip).ProviderPath)
try {
  $names = @($z.Entries | ForEach-Object { $_.FullName })
  foreach ($n in $names) {
    if ($n.Contains('\') -or $n.StartsWith('/') -or $n.Contains(':') -or @($n.Split('/') | Where-Object { $_ -eq '..' }).Count -gt 0) {
      Fail "zip entry outside the app: $n"
    }
    if (-not $n.StartsWith($top)) { Fail "every entry must be under $top ($n is not)" }
  }
  foreach ($need in @($exeName, "${top}flutter_windows.dll")) {
    if ($names -notcontains $need) { Fail "no $($need.Substring($top.Length)) in $top" }
  }
  if ($Arch -or $Version) {
    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("hook-verify-" + [Guid]::NewGuid().ToString('N') + '.exe')
    [IO.Compression.ZipFileExtensions]::ExtractToFile($z.GetEntry($exeName), $tmp)
  }
} finally { $z.Dispose() }

try {
  if ($Arch) {
    $b = [IO.File]::ReadAllBytes($tmp)
    $pe = if ($b.Length -ge 0x40) { [BitConverter]::ToInt32($b, 0x3C) } else { -1 }
    if ($pe -lt 0 -or $pe + 6 -gt $b.Length -or $b[$pe] -ne 0x50 -or $b[$pe + 1] -ne 0x45 -or $b[$pe + 2] -ne 0 -or $b[$pe + 3] -ne 0) {
      Fail 'shinphony_hook_app.exe is not a PE file'
    }
    $machine = [BitConverter]::ToUInt16($b, $pe + 4)
    if ($machine -ne $machines[$Arch]) { Fail ("PE machine is 0x{0:X4}, want {1} (0x{2:X4})" -f $machine, $Arch, $machines[$Arch]) }
  }
  if ($Version) {
    $pv = [Diagnostics.FileVersionInfo]::GetVersionInfo($tmp).ProductVersion
    if ($pv -ne $Version) { Fail "ProductVersion is '$pv', want '$Version'" }
  }
} finally {
  if ($tmp) { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue }
}
Write-Output "ok: $Zip ($sha)"
