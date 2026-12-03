# Tests package_windows.ps1, verify_windows_release.ps1 and the refusals of
# release_windows.ps1 without building anything.
#   powershell -NoProfile -ExecutionPolicy Bypass -File tool\test_release_windows.ps1
$ErrorActionPreference = 'Continue'
Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem

$here = $PSScriptRoot
$work = Join-Path ([IO.Path]::GetTempPath()) ("hook-release-test-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $work | Out-Null
$script:fails = 0

function Run-Script([string]$script, [string[]]$argv) {
  $out = Join-Path $work 'out.txt'
  & powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $here $script) @argv > $out 2>&1
  $code = $LASTEXITCODE
  return @{ code = $code; text = (Get-Content -Raw -LiteralPath $out) + '' }
}

function Check([string]$want, [string]$label, [string]$pattern, [string]$script, [string[]]$argv) {
  $r = Run-Script $script $argv
  $got = if ($r.code -eq 0) { 'ok' } else { 'fail' }
  if ($got -ne $want) {
    Write-Output "FAIL $label (got $got)"; Write-Output $r.text; $script:fails++
  } elseif ($pattern -and -not $r.text.Contains($pattern)) {
    Write-Output "FAIL $label (no '$pattern' in the output)"; Write-Output $r.text; $script:fails++
  } else {
    Write-Output "ok   $label"
  }
}

function Expect([bool]$cond, [string]$label) {
  if ($cond) { Write-Output "ok   $label" } else { Write-Output "FAIL $label"; $script:fails++ }
}

function Zip-Names([string]$zip) {
  $z = [IO.Compression.ZipFile]::OpenRead($zip)
  try { return @($z.Entries | ForEach-Object { $_.FullName }) } finally { $z.Dispose() }
}

function Zip-With([string]$zip, [string[]]$names) {
  $z = [IO.Compression.ZipFile]::Open($zip, [IO.Compression.ZipArchiveMode]::Create)
  try {
    foreach ($n in $names) {
      $w = New-Object IO.StreamWriter($z.CreateEntry($n).Open())
      $w.Write('x'); $w.Dispose()
    }
  } finally { $z.Dispose() }
}

function Sha([string]$path) { (Get-FileHash -Algorithm SHA256 -LiteralPath $path).Hash.ToLowerInvariant() }

try {
  # A fake runner folder: the exe is any Windows program (its version is not ours).
  $runner = Join-Path $work 'Release'
  New-Item -ItemType Directory -Path (Join-Path $runner 'data\flutter_assets') -Force | Out-Null
  Copy-Item -LiteralPath (Join-Path $env:SystemRoot 'System32\whoami.exe') -Destination (Join-Path $runner 'shinphony_hook_app.exe')
  Set-Content -LiteralPath (Join-Path $runner 'flutter_windows.dll') -Value 'dll'
  Set-Content -LiteralPath (Join-Path $runner 'data\flutter_assets\AssetManifest.bin') -Value 'assets'
  $noexe = Join-Path $work 'NoExe'
  New-Item -ItemType Directory -Path $noexe | Out-Null
  Set-Content -LiteralPath (Join-Path $noexe 'flutter_windows.dll') -Value 'dll'

  $pkg = 'package_windows.ps1'
  Check fail 'package: no arguments'      'usage'                  $pkg @()
  Check fail 'package: no app exe'        'shinphony_hook_app.exe' $pkg @($noexe, (Join-Path $work 'noexe.zip'))
  Check ok   'package: runner folder'     ''                       $pkg @($runner, (Join-Path $work 'a.zip'))
  Check fail 'package: zip exists'        'exists'                 $pkg @($runner, (Join-Path $work 'a.zip'))
  Check ok   'package: again'             ''                       $pkg @($runner, (Join-Path $work 'b.zip'))
  $names = Zip-Names (Join-Path $work 'a.zip')
  Expect ($names -contains 'Shinphony Hook/shinphony_hook_app.exe') 'package: exe in one top folder'
  Expect ($names -contains 'Shinphony Hook/data/flutter_assets/AssetManifest.bin') 'package: nested files with /'
  Expect (@($names | Where-Object { -not $_.StartsWith('Shinphony Hook/') -or $_.Contains('\') }).Count -eq 0) 'package: every entry under the top folder, no backslash'
  $sorted = [string[]]$names.Clone(); [Array]::Sort($sorted, [StringComparer]::Ordinal)
  Expect ((($names -join '|') -ceq ($sorted -join '|'))) 'package: entries sorted'
  Expect ((Sha (Join-Path $work 'a.zip')) -eq (Sha (Join-Path $work 'b.zip'))) 'package: same folder, same zip'

  $verify = 'verify_windows_release.ps1'
  $good = Join-Path $work 'a.zip'
  Zip-With (Join-Path $work 'noapp.zip') @('Shinphony Hook/flutter_windows.dll')
  Zip-With (Join-Path $work 'nodll.zip') @('Shinphony Hook/shinphony_hook_app.exe')
  Zip-With (Join-Path $work 'nested.zip') @('a/b/shinphony_hook_app.exe', 'a/b/flutter_windows.dll')
  Zip-With (Join-Path $work 'escape.zip') @('Shinphony Hook/shinphony_hook_app.exe', 'Shinphony Hook/../evil.txt')
  Zip-With (Join-Path $work 'twotop.zip') @('Shinphony Hook/shinphony_hook_app.exe', 'Other/x.txt')
  Check fail 'verify: no arguments'       'usage'                  $verify @()
  Check fail 'verify: missing zip'        'no such zip'            $verify @((Join-Path $work 'none.zip'))
  Check ok   'verify: packaged zip'       ''                       $verify @($good)
  Check ok   'verify: sha256 matches'     ''                       $verify @($good, '-Sha256', (Sha $good))
  Check fail 'verify: sha256 mismatch'    'sha256'                 $verify @($good, '-Sha256', '0000')
  Check fail 'verify: no app exe'         'shinphony_hook_app.exe' $verify @((Join-Path $work 'noapp.zip'))
  Check fail 'verify: no flutter_windows.dll' 'flutter_windows.dll' $verify @((Join-Path $work 'nodll.zip'))
  Check fail 'verify: app two folders deep' 'Shinphony Hook/'      $verify @((Join-Path $work 'nested.zip'))
  Check fail 'verify: entry escapes'      'outside'                $verify @((Join-Path $work 'escape.zip'))
  Check fail 'verify: second top folder'  'Shinphony Hook/'        $verify @((Join-Path $work 'twotop.zip'))
  Check fail 'verify: ProductVersion differs' 'ProductVersion'     $verify @($good, '-Version', '0.1.0+3')
  Check ok   'verify: PE machine amd64'   ''                       $verify @($good, '-Arch', 'amd64')
  Check fail 'verify: PE machine differs' 'machine'                $verify @($good, '-Arch', 'arm64')
  Check fail 'verify: unknown arch'       'arch'                   $verify @($good, '-Arch', 'x86')

  # release_windows.ps1: never a real build from a test. SHINPHONY_TEST makes
  # it refuse; the cases without it each fail before anything is built.
  $rel = 'release_windows.ps1'
  $repo = (& git -C $here rev-parse --show-toplevel).Trim()
  $head = (& git -C $repo rev-parse HEAD).Trim()
  $env:SHINPHONY_TEST = '1'
  Check fail 'release: no arguments'      'usage'                  $rel @()
  Check fail 'release: refused under SHINPHONY_TEST' 'SHINPHONY_TEST' $rel @($head, (Join-Path $work 'outA'), '-BuildNumber', '3', '-Release')
  Check fail 'release: no build number'   '-BuildNumber'           $rel @($head, (Join-Path $work 'out0'))
  Check fail 'release: build number 1.2'  '-BuildNumber'           $rel @($head, (Join-Path $work 'out0'), '-BuildNumber', '1.2')
  Check fail 'release: build number zero' '-BuildNumber'           $rel @($head, (Join-Path $work 'out0'), '-BuildNumber', '0')
  # -NameOnly prints the asset and staging release names and builds nothing (also under SHINPHONY_TEST).
  $short = ((Get-Content -LiteralPath (Join-Path $repo 'app\pubspec.yaml') | Select-String '^version:\s*([0-9.]+)').Matches[0].Groups[1].Value)
  Check ok   'release: names only'        "shinphony-hook-app-$short-3-windows-" $rel @($head, '-BuildNumber', '3', '-NameOnly')
  $r = Run-Script $rel @($head, '-BuildNumber', '3', '-NameOnly')
  Expect (-not $r.text.Contains('+')) 'release: no + in the asset name'
  Expect ($r.text.Contains("hook-app-windows-$short-3")) 'release: staging release name'
  Remove-Item Env:\SHINPHONY_TEST
  # A Flutter that is not the pinned one: every later step would fail on it too.
  $fake = Join-Path $work 'fakeflutter'
  New-Item -ItemType Directory -Path $fake | Out-Null
  Set-Content -LiteralPath (Join-Path $fake 'flutter.bat') -Value "@echo {`"frameworkVersion`":`"3.0.0`"}`r`n@exit /b 1" -Encoding Ascii
  $savedPath = $env:Path
  $env:Path = "$fake;$savedPath"
  try {
    Check fail 'release: refused without -Release' '-Release'      $rel @($head, (Join-Path $work 'outA'), '-BuildNumber', '3')
    Check fail 'release: unknown commit'  'unknown commit'         $rel @('0123456789abcdef0123', (Join-Path $work 'out1'), '-BuildNumber', '3', '-Release')
    Check fail 'release: other Flutter'   'Flutter 3.47.9'         $rel @($head, (Join-Path $work 'out2'), '-BuildNumber', '3', '-Release')
    New-Item -ItemType Directory -Path (Join-Path $work 'out3') | Out-Null
    Set-Content -LiteralPath (Join-Path $work 'out3\old.txt') -Value 'old'
    Check fail 'release: out-dir not empty' 'not empty'            $rel @($head, (Join-Path $work 'out3'), '-BuildNumber', '3', '-Release')
  } finally { $env:Path = $savedPath }
  $wrote = @('outA', 'out0', 'out1', 'out2') | Where-Object { Test-Path -LiteralPath (Join-Path $work $_) }
  Expect (@($wrote).Count -eq 0) 'release: nothing written on a refusal'
  $wt = @(& git -C $repo worktree list --porcelain | Where-Object { $_ -like 'worktree *hook-release-*' })
  Expect ($wt.Count -eq 0) 'release: no worktree left behind'
} finally {
  Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
}

if ($script:fails -eq 0) { Write-Output 'all passed'; exit 0 }
Write-Output "$($script:fails) failed"
exit 1
