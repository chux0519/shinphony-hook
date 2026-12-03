# Local Windows release of the Hook App (unsigned; integrity comes from the
# signed TUF release that pins the zip's sha256). Builds a given commit of this
# repo in a clean worktree with Flutter 3.47.9 and writes to <out-dir>:
#   shinphony-hook-app-<short>-<build>-windows-<arch>.zip (no '+' in asset names), its .sha256, and
#   manifest.json {commit, version "<short>+<build>", short, build, arch, file,
#   sha256, size, flutter, signed, stagingRelease, builtAt}.
# The zip holds the runner folder in one top folder "Shinphony Hook"; the exe's
# VERSIONINFO ProductVersion is "<short>+<build>" (Flutter's --build-number).
# The staging release for the zip is hook-app-windows-<short>-<build>.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File tool\release_windows.ps1 <commit> <out-dir> -BuildNumber <n> -Release
#   powershell ... tool\release_windows.ps1 <commit> -BuildNumber <n> -NameOnly   (prints the names, builds nothing)
#
# -Release is required; the script refuses whenever SHINPHONY_TEST is set, so
# a test never builds a release. <n> is the app's own build number, one more
# than the last release's; it is never derived from anything.
# The arch is this machine's (amd64 or arm64). flutter must be on PATH.
param([string]$Commit, [string]$OutDir, [string]$BuildNumber, [switch]$Release, [switch]$NameOnly)
$ErrorActionPreference = 'Continue'
$pinnedFlutter = '3.47.9'

function Fail([string]$m) { [Console]::Error.WriteLine("release failed: $m"); exit 1 }
if (-not $Commit -or (-not $OutDir -and -not $NameOnly)) {
  [Console]::Error.WriteLine('usage: release_windows.ps1 <commit> <out-dir> -BuildNumber <n> -Release | <commit> -BuildNumber <n> -NameOnly'); exit 2
}
if ($BuildNumber -notmatch '^[1-9][0-9]*$') { Fail "-BuildNumber <positive integer> is required: the app's own build number, one more than the last release" }
if ($env:OS -ne 'Windows_NT') { Fail 'Windows only' }
$hostArch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
switch ($hostArch) {
  'AMD64' { $arch = 'amd64'; $buildArch = 'x64' }
  'ARM64' { $arch = 'arm64'; $buildArch = 'arm64' }
  default { Fail "unsupported arch: $hostArch" }
}

$repo = (& git -C $PSScriptRoot rev-parse --show-toplevel 2>$null | Out-String).Trim()
if (-not $repo) { Fail 'not inside a git checkout' }
function Resolve-Commit { (& git -C $repo rev-parse --verify --quiet "$Commit^{commit}" 2>$null | Out-String).Trim() }
$resolved = Resolve-Commit
if (-not $resolved) {
  & git -C $repo fetch -q origin 2>$null | Out-Null
  $resolved = Resolve-Commit
}
if (-not $resolved) { Fail "unknown commit: $Commit" }

$pubspec = (& git -C $repo show "${resolved}:app/pubspec.yaml" 2>$null | Out-String)
if ($pubspec -notmatch '(?m)^version:\s*([0-9]+\.[0-9]+\.[0-9]+)') { Fail "commit $resolved has no app/pubspec.yaml version" }
$short = $Matches[1]
$version = "$short+$BuildNumber"
$name = "shinphony-hook-app-$short-$BuildNumber-windows-$arch.zip"
$staging = "hook-app-windows-$short-$BuildNumber"
if ($NameOnly) { Write-Output $name; Write-Output $staging; exit 0 }

if ($env:SHINPHONY_TEST) { Fail 'SHINPHONY_TEST is set: no release build from a test' }
if (-not $Release) { Fail '-Release is required: this builds a release zip' }

$out = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutDir)
if ((Test-Path -LiteralPath $out) -and @(Get-ChildItem -LiteralPath $out -Force).Count -gt 0) { Fail "out-dir is not empty: $out" }

$found = ''
try { $found = ((& flutter --version --machine 2>$null | Out-String) | ConvertFrom-Json).frameworkVersion } catch { }
if ($found -ne $pinnedFlutter) { Fail "Flutter $pinnedFlutter is required (found '$found' on PATH)" }

$work = Join-Path ([IO.Path]::GetTempPath()) ('hook-release-' + [Guid]::NewGuid().ToString('N'))
$src = Join-Path $work 'src'
$log = Join-Path $work 'build.log'
New-Item -ItemType Directory -Path $work | Out-Null
function Fail-Build([string]$m) {
  if (Test-Path -LiteralPath $log) { Get-Content -LiteralPath $log -Tail 30 | ForEach-Object { [Console]::Error.WriteLine($_) } }
  Fail $m
}
try {
  & git -C $repo worktree add -q --detach $src $resolved 2>&1 | Out-Null
  if ($LASTEXITCODE -ne 0) { Fail "could not check out $resolved" }
  $app = Join-Path $src 'app'
  Push-Location -LiteralPath $app
  try {
    Write-Output "building $resolved as $version ($arch)"
    & flutter --suppress-analytics pub get > $log 2>&1
    if ($LASTEXITCODE -ne 0) { Fail-Build 'flutter pub get failed' }
    & git checkout -q -- pubspec.lock 2>&1 | Out-Null
    & flutter --suppress-analytics build windows --release --build-number $BuildNumber > $log 2>&1
    if ($LASTEXITCODE -ne 0) { Fail-Build 'flutter build windows failed' }
  } finally { Pop-Location }
  $runner = Join-Path $app "build\windows\$buildArch\runner\Release"
  if (-not (Test-Path -LiteralPath (Join-Path $runner 'shinphony_hook_app.exe'))) { Fail "no app was built in $runner" }

  New-Item -ItemType Directory -Path $out -Force | Out-Null
  $zip = Join-Path $out $name
  & (Join-Path $PSScriptRoot 'package_windows.ps1') $runner $zip | Out-Null
  if ($LASTEXITCODE -ne 0 -or -not (Test-Path -LiteralPath $zip)) { Fail 'packaging failed' }
  $sha = (Get-FileHash -Algorithm SHA256 -LiteralPath $zip).Hash.ToLowerInvariant()
  $size = (Get-Item -LiteralPath $zip).Length
  $utf8 = New-Object Text.UTF8Encoding($false)
  [IO.File]::WriteAllText("$zip.sha256", "$sha  $name`n", $utf8)
  $manifest = [ordered]@{
    v = 1; commit = $resolved; version = $version; short = $short; build = [int]$BuildNumber
    arch = $arch; bundleId = 'net.potafree.shinphony.hook'; file = $name; sha256 = $sha; size = $size
    flutter = $pinnedFlutter; signed = $false; stagingRelease = $staging
    builtAt = [DateTime]::UtcNow.ToString('yyyy-MM-ddTHH:mm:ssZ')
  }
  [IO.File]::WriteAllText((Join-Path $out 'manifest.json'), ($manifest | ConvertTo-Json) + "`n", $utf8)

  & (Join-Path $PSScriptRoot 'verify_windows_release.ps1') $zip -Sha256 $sha -Arch $arch -Version $version
  if ($LASTEXITCODE -ne 0) { Fail 'the zip did not verify' }
  Write-Output $zip
} finally {
  & git -C $repo worktree remove --force $src 2>&1 | Out-Null
  & git -C $repo worktree prune 2>&1 | Out-Null
  Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
}
exit 0
