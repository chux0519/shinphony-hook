package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func psLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// powershellArgument is the -EncodedCommand value for a fixed script: PowerShell
// is started with UTF-16 script text, never with interpolated command-line
// arguments.
func powershellArgument(script string) string {
	words := utf16.Encode([]rune("$ErrorActionPreference='Stop'; $ProgressPreference='SilentlyContinue'; " + script))
	raw := make([]byte, 2*len(words))
	for i, w := range words {
		binary.LittleEndian.PutUint16(raw[2*i:], w)
	}
	return base64.StdEncoding.EncodeToString(raw)
}
func powershell(script string) error {
	return serviceCommand("powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", powershellArgument(script))
}

// The per-user task's fixed script. Every step names itself on stdout, so a
// failure is reported as the step that failed (TF 159: the pairing warning only
// said "Could not start Shinphony Hook"). A task this account already
// registered for the very same binary is started instead of refused: that is
// the state a pairing leaves behind when its start was interrupted.
const windowsServiceTaskScriptHead = `$ErrorActionPreference = 'Stop'
$name = `

const windowsServiceTaskScriptTail = `
$user = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
` + windowsTaskSchedulerConnect + `
$existing = @($root.GetTasks(1)) | Where-Object { $_.Name -eq $name } | Select-Object -First 1
if ($null -ne $existing) {
  $actionExe = [string]$existing.Definition.Actions.Item(1).Path
  $actionArgs = [string]$existing.Definition.Actions.Item(1).Arguments
  $ours = ($actionExe -eq $exe) -or (($conhost -ne '') -and ($actionExe -eq $conhost) -and $actionArgs.Contains($exe))
  # An older release of this Hook, in this Hook's own folder, is ours too: every
  # update renames the binary, so the task still names the previous one (TF 162:
  # "belongs to a different helper"). Only a helper outside this folder, or a
  # file that is not a release name, is refused.
  if (-not $ours) {
    $candidate = $actionExe
    if ([System.IO.Path]::GetFileName($actionExe) -ieq 'conhost.exe') {
      $m = [regex]::Match($actionArgs, '^\s*--headless\s+"([^"]+)"')
      if ($m.Success) { $candidate = $m.Groups[1].Value }
    }
    $sameFolder = [string]::Equals([System.IO.Path]::GetDirectoryName($candidate), [System.IO.Path]::GetDirectoryName($exe), [System.StringComparison]::OrdinalIgnoreCase)
    $releaseName = [System.IO.Path]::GetFileName($candidate) -match '^shinphony-hook-[0-9a-f]{64}\.exe$'
    $ours = $sameFolder -and $releaseName
  }
  if (-not $ours) { throw 'shinphony_service_other_binary' }
  if (($actionExe -eq $execute) -and ($actionArgs -eq $arguments)) {
    try { $existing.Run($null) | Out-Null } catch { throw ('shinphony_service_start_failed: ' + $_.Exception.Message) }
    Write-Output 'shinphony_service_started_existing'
    return
  }
  # Our Hook in an older form (the bare exe opens a console window, TF 161):
  # stop it and register the current action over it.
  try { $existing.Stop(0) } catch { }
}
# An older release of this Hook may still be running from this folder (started
# by an earlier task definition or pairing): it holds the service socket, so the
# new task starts and exits and the install reports "not ready" (TF 166, user
# machine). Stop only release binaries in this folder other than $exe itself;
# the process running this install is $exe and is never touched.
$folder = [System.IO.Path]::GetDirectoryName($exe)
Get-Process -ErrorAction SilentlyContinue | Where-Object {
  $_.Path -and
  [string]::Equals([System.IO.Path]::GetDirectoryName($_.Path), $folder, [System.StringComparison]::OrdinalIgnoreCase) -and
  ([System.IO.Path]::GetFileName($_.Path) -match '^shinphony-hook-[0-9a-f]{64}\.exe$') -and
  -not [string]::Equals($_.Path, $exe, [System.StringComparison]::OrdinalIgnoreCase)
} | ForEach-Object { Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue }
# The task: at this user's logon, as this user (interactive token, not
# elevated), restarted 3 times a minute apart, no time limit, one instance.
$def = $scheduler.NewTask(0)
$def.Principal.UserId = $user
$def.Principal.LogonType = 3
$def.Principal.RunLevel = 0
$trigger = $def.Triggers.Create(9)
$trigger.UserId = $user
$def.Settings.DisallowStartIfOnBatteries = $false
$def.Settings.StopIfGoingOnBatteries = $false
$def.Settings.ExecutionTimeLimit = 'PT0S'
$def.Settings.RestartCount = 3
$def.Settings.RestartInterval = 'PT1M'
$def.Settings.MultipleInstances = 2
$action = $def.Actions.Create(0)
$action.Path = $execute
$action.Arguments = $arguments
try { $task = $root.RegisterTaskDefinition($name, $def, 6, $null, $null, 3) } catch { throw ('shinphony_service_task_failed: ' + $_.Exception.Message) }
try { $task.Run($null) | Out-Null } catch { throw ('shinphony_service_start_failed: ' + $_.Exception.Message) }
Write-Output 'shinphony_service_registered'`

// windowsTaskSchedulerConnect opens the task scheduler through its COM API.
// The ScheduledTasks cmdlets and Get-CimInstance go through CIM, which a
// standard user is refused over SSH ("Cannot connect to CIM server. Access
// denied"); Schedule.Service works there.
const windowsTaskSchedulerConnect = `$scheduler = New-Object -ComObject Schedule.Service
$scheduler.Connect()
$root = $scheduler.GetFolder('\')`

// windowsServiceTaskScript is the whole fixed script for one task. $exe is the
// Hook that identifies the task as ours; $execute/$arguments are the action to
// register; $conhost is set only for the headless form.
func windowsServiceTaskScript(name string, action windowsTaskAction) string {
	return windowsServiceTaskScriptHead + psLiteral(name) +
		`; $exe = ` + psLiteral(action.Program) +
		`; $execute = ` + psLiteral(action.Execute) +
		`; $arguments = ` + psLiteral(action.Arguments) +
		`; $conhost = ` + psLiteral(action.Conhost) + windowsServiceTaskScriptTail
}

// windowsConhostPath is %SystemRoot%\System32\conhost.exe when it exists.
func windowsConhostPath() string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	path := filepath.Join(root, "System32", "conhost.exe")
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return path
}

// windowsServiceTaskAction is the task action for this computer: headless under
// conhost.exe when this Windows build supports it, else the Hook itself. The
// probe is one version call and one stat, done at install.
func windowsServiceTaskAction(exe, arguments string) windowsTaskAction {
	build := windows.RtlGetVersion().BuildNumber
	return windowsTaskActionFor(exe, `"`+exe+`"`, arguments, windowsConhostPath(), windowsHeadlessConsoleSupported(build))
}

// serviceTaskError maps what the script reported to the step that failed. The
// output itself is never shown: it can carry paths (support-safe rule).
func serviceTaskError(out string) error {
	switch {
	case strings.Contains(out, "shinphony_service_other_binary"):
		return errServiceTaskOtherBinary
	case strings.Contains(out, "shinphony_service_start_failed"):
		return errServiceTaskStart
	case strings.Contains(out, "shinphony_service_task_failed"):
		// Registration is the one step Windows may refuse without elevation.
		if strings.Contains(out, "Access is denied") || strings.Contains(out, "0x80070005") {
			return errServiceTaskNeedsAdmin
		}
		return errServiceTaskRegister
	}
	return errServiceTaskRegister
}

// powershellReported runs a fixed script and returns its combined output, for
// scripts whose stages report themselves.
func powershellReported(script string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", powershellArgument(script))
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

// windowsServiceArguments are the Hook's own arguments in the task action.
func windowsServiceArguments(dir, creds string) string {
	return "--state-dir " + syscall.EscapeArg(dir) + " --credentials-dir " + syscall.EscapeArg(creds) + " supervise"
}

func installService(dir, creds string) error {
	exe, err := serviceExecutable(dir)
	if err != nil {
		return err
	}
	if err = writeCLIPath(dir, exe); err != nil {
		return err
	}
	out, err := powershellReported(windowsServiceTaskScript(serviceName(dir), windowsServiceTaskAction(exe, windowsServiceArguments(dir, creds))))
	if err != nil {
		return serviceTaskError(out)
	}
	if err = awaitService(dir); err != nil {
		return err
	}
	fmt.Println(`{"installed":true,"scope":"logged-in-user","service":"` + serviceName(dir) + `"}`)
	return nil
}

// windowsServiceTaskCurrentScript reports whether the task already runs the
// current action. It only reads.
func windowsServiceTaskCurrentScript(name string, action windowsTaskAction) string {
	return `$name = ` + psLiteral(name) + `; $execute = ` + psLiteral(action.Execute) + `; $arguments = ` + psLiteral(action.Arguments) + `
` + windowsTaskSchedulerConnect + `
$existing = @($root.GetTasks(1)) | Where-Object { $_.Name -eq $name } | Select-Object -First 1
if (($null -ne $existing) -and ([string]$existing.Definition.Actions.Item(1).Path -eq $execute) -and ([string]$existing.Definition.Actions.Item(1).Arguments -eq $arguments)) { Write-Output 'shinphony_service_current' }`
}

// refreshService re-registers a running service of this binary whose task still
// has an older action (TF 161: the bare exe, which opens a console window). A
// check that cannot run leaves the working service alone.
func refreshService(dir, creds, exe string) error {
	action := windowsServiceTaskAction(exe, windowsServiceArguments(dir, creds))
	out, err := powershellReported(windowsServiceTaskCurrentScript(serviceName(dir), action))
	if err != nil || strings.Contains(out, "shinphony_service_current") {
		fmtInstalled()
		return nil
	}
	return installService(dir, creds)
}

func uninstallService(dir string) error {
	if err := powershell(windowsServiceUninstallScript(serviceName(dir))); err != nil {
		return err
	}
	stopServiceProcesses(filepath.Clean(dir), os.Getpid())
	return awaitStopped(dir)
}

// windowsServiceUninstallScript stops and removes this account's task.
func windowsServiceUninstallScript(name string) string {
	return `$name=` + psLiteral(name) + `
` + windowsTaskSchedulerConnect + `
$task = @($root.GetTasks(1)) | Where-Object { $_.Name -eq $name } | Select-Object -First 1
if ($null -ne $task) {
  $owner=[string]$task.Definition.Principal.UserId; if($owner -notlike 'S-1-*'){$owner=([System.Security.Principal.NTAccount]::new($owner)).Translate([System.Security.Principal.SecurityIdentifier]).Value}
  if($owner -ne [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value){throw 'owner_mismatch'}
  try { $task.Stop(0) } catch { }
  $root.DeleteTask($name, 0)
}`
}

// serviceProcessName and serviceProcessArgs pick a release supervisor or worker.
var (
	serviceProcessName = regexp.MustCompile(`(?i)^(shinphony-hook|agent)-[0-9a-f]{64}\.exe$`)
	serviceProcessArgs = regexp.MustCompile(`\s(supervise|serve)\s*$`)
)

// stopServiceProcesses ends every release supervisor or worker still running
// from the state folder, except keep: once the task's own process has exited,
// stopping the task no longer reaches the supervisor it started, and that old
// worker keeps the service socket. It reads processes without CIM (refused over
// SSH for a standard user): the image path and the command line come from the
// process itself.
func stopServiceProcesses(folder string, keep int) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if int(e.ProcessID) == keep || !serviceProcessName.MatchString(windows.UTF16ToString(e.ExeFile[:])) {
			continue
		}
		stopServiceProcess(e.ProcessID, folder)
	}
}

func stopServiceProcess(pid uint32, folder string) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	var name [windows.MAX_LONG_PATH]uint16
	size := uint32(len(name))
	if windows.QueryFullProcessImageName(h, 0, &name[0], &size) != nil ||
		!strings.EqualFold(filepath.Dir(windows.UTF16ToString(name[:size])), folder) {
		return
	}
	if line, ok := processCommandLine(h); ok && serviceProcessArgs.MatchString(line) {
		_ = windows.TerminateProcess(h, 1)
	}
}

// processCommandLine reads a process's command line (Windows 8.1 and later).
func processCommandLine(h windows.Handle) (string, bool) {
	buf := make([]byte, 4096)
	for {
		var n uint32
		err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &n)
		if err == nil {
			return (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String(), true
		}
		if n <= uint32(len(buf)) || n > 1<<20 {
			return "", false
		}
		buf = make([]byte, n)
	}
}

// The background task runs as the user (never elevated), so the supervisor can
// leave its worker's last error in the state directory: the DACL, not the owner,
// decides that write, and the folder grants this account FullControl. That one
// file is how `install-service` turns a timeout into a step (TF 160).

// windowsServiceLogName is the worker's last-failure log inside the state folder.
const windowsServiceLogName = "service.log"

// windowsServiceLogLimit bounds both what is kept and what is read back.
const windowsServiceLogLimit = 8 * 1024

// recordServiceLog replaces the log with the worker's last failure. It is a
// diagnostic, never state, so a write that fails is ignored.
func recordServiceLog(dir, detail string) {
	detail = strings.TrimSpace(strings.ReplaceAll(detail, "\r\n", "\n"))
	if len(detail) > windowsServiceLogLimit/2 {
		detail = detail[len(detail)-windowsServiceLogLimit/2:]
	}
	_ = os.WriteFile(filepath.Join(dir, windowsServiceLogName), []byte("worker_exit "+detail), 0600)
}

// windowsServiceLogText is the log's content, empty when there is none.
func windowsServiceLogText(dir string) string {
	file, err := os.Open(filepath.Join(dir, windowsServiceLogName))
	if err != nil {
		return ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, windowsServiceLogLimit))
	if err != nil {
		return ""
	}
	return string(data)
}

// windowsServiceLogSaysFolderUnsafe reports whether the worker itself rejected
// the state folder.
func windowsServiceLogSaysFolderUnsafe(dir string) bool {
	return strings.Contains(windowsServiceLogText(dir), unsafeStateDirectory)
}

// windowsFolderOwnerIsAdministrators reports whether the folder an elevated
// pairing leaves behind is still owned by BUILTIN\Administrators.
func windowsFolderOwnerIsAdministrators(dir string) bool {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	administrators, err := windowsAdministratorsSID()
	return err == nil && owner.Equals(administrators)
}

// windowsServiceFolderOwner is a variable so the mapping below can be tested for
// the folder an elevated pairing creates, without creating one here.
var windowsServiceFolderOwner = windowsFolderOwnerIsAdministrators

// serviceNotReadyHint explains a service that registered but never answered: the
// worker's own log says it rejected the folder, and the folder is owned by
// Administrators.
func serviceNotReadyHint(dir string) error {
	if !windowsServiceLogSaysFolderUnsafe(dir) || !windowsServiceFolderOwner(dir) {
		return nil
	}
	return errServiceFolderOwner
}
