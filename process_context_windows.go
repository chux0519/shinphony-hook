//go:build windows

package main

import (
	"context"
	"golang.org/x/sys/windows"
	"strconv"
	"strings"
	"unicode/utf16"
	"unsafe"
)

func processStart(ctx context.Context, pid int) string {
	if ctx.Err() != nil || pid <= 1 {
		return ""
	}
	handle, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if e != nil {
		return ""
	}
	defer windows.CloseHandle(handle)
	var created, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(handle, &created, &exit, &kernel, &user) != nil {
		return ""
	}
	return strconv.FormatUint(uint64(created.HighDateTime)<<32|uint64(created.LowDateTime), 10)
}
func processEntry(ctx context.Context, pid int) *windows.ProcessEntry32 {
	if ctx.Err() != nil || pid <= 1 {
		return nil
	}
	snapshot, e := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if e != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for e = windows.Process32First(snapshot, &entry); e == nil; e = windows.Process32Next(snapshot, &entry) {
		if int(entry.ProcessID) == pid {
			return &entry
		}
		if ctx.Err() != nil {
			return nil
		}
	}
	return nil
}
func processParent(ctx context.Context, pid int) int {
	e := processEntry(ctx, pid)
	if e == nil {
		return 0
	}
	return int(e.ParentProcessID)
}
func processName(ctx context.Context, pid int) string {
	e := processEntry(ctx, pid)
	if e == nil {
		return ""
	}
	return windows.UTF16ToString(e.ExeFile[:])
}

func processEnv(ctx context.Context, pid int) map[string]string {
	out := map[string]string{}
	if ctx.Err() != nil || pid <= 4 {
		return out
	}
	handle, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if e != nil {
		return out
	}
	defer windows.CloseHandle(handle)
	var info windows.PROCESS_BASIC_INFORMATION
	if windows.NtQueryInformationProcess(handle, windows.ProcessBasicInformation, unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), nil) != nil || info.PebBaseAddress == nil {
		return out
	}
	read := func(at uintptr, buf unsafe.Pointer, size uintptr) bool {
		var n uintptr
		return at != 0 && windows.ReadProcessMemory(handle, at, (*byte)(buf), size, &n) == nil && n == size
	}
	var peb windows.PEB
	if !read(uintptr(unsafe.Pointer(info.PebBaseAddress)), unsafe.Pointer(&peb), unsafe.Sizeof(peb)) {
		return out
	}
	var params windows.RTL_USER_PROCESS_PARAMETERS
	if !read(uintptr(unsafe.Pointer(peb.ProcessParameters)), unsafe.Pointer(&params), unsafe.Sizeof(params)) {
		return out
	}
	size := params.EnvironmentSize &^ 1
	if size == 0 || size > 1<<20 {
		return out
	}
	block := make([]uint16, size/2)
	if !read(uintptr(params.Environment), unsafe.Pointer(&block[0]), size) {
		return out
	}
	for _, f := range strings.Split(string(utf16.Decode(block)), "\x00") {
		k, v, ok := strings.Cut(f, "=")
		if k = strings.ToUpper(k); ok && terminalEnvKeys[k] && v != "" && len(v) <= 1024 {
			out[k] = v
		}
	}
	return out
}
