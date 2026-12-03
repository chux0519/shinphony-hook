# Runs a program in the signed-in user's interactive desktop session (an SSH
# session has no desktop to duplicate) through a temporary scheduled task,
# waits for it, prints the file it wrote and removes the task.
#
#   powershell -NoProfile -File tool\run_interactive.ps1 -Exe <path> -Arguments "<args>" -OutFile <path> [-TimeoutSeconds 120]
param(
  [Parameter(Mandatory = $true)][string]$Exe,
  [string]$Arguments = '',
  [Parameter(Mandatory = $true)][string]$OutFile,
  [int]$TimeoutSeconds = 120
)
$ErrorActionPreference = 'Stop'
$name = 'ScreenHostBench-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
Remove-Item -Force -ErrorAction SilentlyContinue $OutFile
$action = New-ScheduledTaskAction -Execute $Exe -Argument $Arguments -WorkingDirectory (Split-Path -Parent $Exe)
$principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Seconds $TimeoutSeconds)
Register-ScheduledTask -TaskName $name -Action $action -Principal $principal -Settings $settings | Out-Null
try {
  Start-ScheduledTask -TaskName $name
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds + 10)
  Start-Sleep -Milliseconds 500
  while ((Get-ScheduledTask -TaskName $name).State -eq 'Running' -and (Get-Date) -lt $deadline) {
    Start-Sleep -Milliseconds 250
  }
  $info = Get-ScheduledTaskInfo -TaskName $name
  if (Test-Path $OutFile) { Get-Content -Raw $OutFile } else { Write-Output ('{"ok":false,"step":"no-output","taskResult":' + $info.LastTaskResult + '}') }
} finally {
  Stop-ScheduledTask -TaskName $name -ErrorAction SilentlyContinue
  Unregister-ScheduledTask -TaskName $name -Confirm:$false
}
