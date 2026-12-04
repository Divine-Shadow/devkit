//go:build windows

package fleetmode

import (
	"context"
	"errors"
	"fmt"

	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

var resourcePSAPI = syscall.NewLazyDLL(systemExe("psapi.dll"))
var resourceGetPerformanceInfo = resourcePSAPI.NewProc("GetPerformanceInfo")
var resourceKernel = syscall.NewLazyDLL(systemExe("kernel32.dll"))
var resourceGetVolumePathName = resourceKernel.NewProc("GetVolumePathNameW")
var resourceGetDiskFreeSpace = resourceKernel.NewProc("GetDiskFreeSpaceExW")
var resourceGetDriveType = resourceKernel.NewProc("GetDriveTypeW")
var resourceGetVolumeName = resourceKernel.NewProc("GetVolumeNameForVolumeMountPointW")
var resourceGetFinalPath = resourceKernel.NewProc("GetFinalPathNameByHandleW")

// Matches PERFORMANCE_INFORMATION's DWORD/SIZE_T layout on the target Windows
// architecture. Values are page counts until applyPerformancePages converts them.
type nativePerformanceInfo struct {
	CB                                                 uint32
	CommitTotal, CommitLimit, CommitPeak               uintptr
	PhysicalTotal, PhysicalAvailable, SystemCache      uintptr
	KernelTotal, KernelPaged, KernelNonpaged, PageSize uintptr
	HandleCount, ProcessCount, ThreadCount             uint32
}

// Only fixed local CIM reads. Each completed fact is emitted independently so a
// denied or timed-out later query cannot discard earlier completed resource data.
const resourceCIMScript = `
$ErrorActionPreference='Stop'
[Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false)
function Emit($field,$value) {
 [Console]::WriteLine((([ordered]@{schemaVersion=1;field=$field;observedAt=[DateTime]::UtcNow.ToString('o');value=$value}) | ConvertTo-Json -Compress -Depth 6))
}
try {
 $system=Get-CimInstance -ClassName Win32_ComputerSystem -OperationTimeoutSec 1
 if ($null -ne $system.AutomaticManagedPagefile) { Emit 'policy' ([bool]$system.AutomaticManagedPagefile) } else { Emit 'policy' $null }
} catch { Emit 'policy' $null }
try {
 $items=@(Get-CimInstance -ClassName Win32_PageFileSetting -OperationTimeoutSec 1 | ForEach-Object { [ordered]@{name=$_.Name;initialMB=$_.InitialSize;maximumMB=$_.MaximumSize} })
 Emit 'settings' $items
} catch { Emit 'settings' $null }
try {
 $items=@(Get-CimInstance -ClassName Win32_PageFileUsage -OperationTimeoutSec 1 | ForEach-Object { [ordered]@{name=$_.Name;allocatedMB=$_.AllocatedBaseSize;currentUsageMB=$_.CurrentUsage;peakUsageMB=$_.PeakUsage} })
 Emit 'usage' $items
} catch { Emit 'usage' $null }
`

func readResourceCIM(parent context.Context) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	cmd := exec.Command(systemExe(filepath.Join("WindowsPowerShell", "v1.0", "powershell.exe")), "-NoProfile", "-NonInteractive", "-Command", resourceCIMScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return runResourceProcess(ctx, cmd, time.Second)
}

func currentResourceSID() string {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return ""
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return ""
	}
	value, err := user.User.Sid.String()
	if err != nil {
		return ""
	}
	return value
}

func hideResourceWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}
func (r *volumeDiagnosticRecorder) native(stage, api string, err error, value *uint64) {
	var code *uint32
	var errno syscall.Errno
	if errors.As(err, &errno) {
		v := uint32(errno)
		code = &v
	}
	r.note(stage, api, code, value)
}
func localFixedVolume(path string, r *volumeDiagnosticRecorder) string {
	if !validLocalWindowsPath(path) {
		r.note("path_validation", "", nil, nil)
		return ""
	}
	for _, api := range []struct {
		proc *syscall.LazyProc
		name string
	}{{resourceGetDriveType, "GetDriveTypeW"}, {resourceGetVolumePathName, "GetVolumePathNameW"}, {resourceGetVolumeName, "GetVolumeNameForVolumeMountPointW"}} {
		if err := api.proc.Find(); err != nil {
			r.native("api_lookup", api.name, err, nil)
			return ""
		}
	}
	root, _ := syscall.UTF16PtrFromString(path[:3])
	kind, _, _ := resourceGetDriveType.Call(uintptr(unsafe.Pointer(root)))
	if kind != 3 {
		value := uint64(kind)
		r.note("drive_type", "GetDriveTypeW", nil, &value)
		return ""
	}
	input, _ := syscall.UTF16PtrFromString(path)
	mount := make([]uint16, 1024)
	ok, _, err := resourceGetVolumePathName.Call(uintptr(unsafe.Pointer(input)), uintptr(unsafe.Pointer(&mount[0])), uintptr(len(mount)))
	if ok == 0 {
		r.native("volume_path", "GetVolumePathNameW", err, nil)
		return ""
	}
	kind, _, _ = resourceGetDriveType.Call(uintptr(unsafe.Pointer(&mount[0])))
	if kind != 3 {
		value := uint64(kind)
		r.note("mapped_drive_type", "GetDriveTypeW", nil, &value)
		return ""
	}
	guid := make([]uint16, 128)
	ok, _, err = resourceGetVolumeName.Call(uintptr(unsafe.Pointer(&mount[0])), uintptr(unsafe.Pointer(&guid[0])), uintptr(len(guid)))
	if ok == 0 {
		r.native("volume_guid", "GetVolumeNameForVolumeMountPointW", err, nil)
		return ""
	}
	value := volumeGUIDRoot(syscall.UTF16ToString(guid))
	if value == "" {
		r.note("volume_guid_parse", "GetVolumeNameForVolumeMountPointW", nil, nil)
	}
	return value
}
func heldVolume(handle syscall.Handle, r *volumeDiagnosticRecorder) string {
	if err := resourceGetFinalPath.Find(); err != nil {
		r.native("api_lookup", "GetFinalPathNameByHandleW", err, nil)
		return ""
	}
	buffer := make([]uint16, 2048)
	n, _, err := resourceGetFinalPath.Call(uintptr(handle), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), 1)
	if n == 0 {
		r.native("handle_volume", "GetFinalPathNameByHandleW", err, nil)
		return ""
	}
	if n >= uintptr(len(buffer)) {
		value := uint64(n)
		r.note("handle_path_bound", "GetFinalPathNameByHandleW", nil, &value)
		return ""
	}
	value := volumeGUIDRoot(syscall.UTF16ToString(buffer))
	if value == "" {
		r.note("handle_guid_parse", "GetFinalPathNameByHandleW", nil, nil)
	}
	return value
}
func openResourceFile(path string, r *volumeDiagnosticRecorder) (syscall.Handle, syscall.ByHandleFileInformation, bool) {
	return openResourceObject(path, r, false)
}
func openResourceVolumeRoot(path string, r *volumeDiagnosticRecorder) (syscall.Handle, syscall.ByHandleFileInformation, bool) {
	if path == "" || volumeGUIDRoot(path) != path {
		r.note("volume_root_validation", "", nil, nil)
		return syscall.InvalidHandle, syscall.ByHandleFileInformation{}, false
	}
	return openResourceObject(path, r, true)
}
func openResourceObject(path string, r *volumeDiagnosticRecorder, directory bool) (syscall.Handle, syscall.ByHandleFileInformation, bool) {
	var info syscall.ByHandleFileInformation
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		r.note("path_encoding", "", nil, nil)
		return syscall.InvalidHandle, info, false
	}
	flags := uint32(0x00200000) // OPEN_REPARSE_POINT; never follow an unexpected object.
	if directory {
		flags |= 0x02000000
	} // BACKUP_SEMANTICS opens directories; no privilege is enabled.
	handle, err := syscall.CreateFile(name, 0x80, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, flags, 0)
	if err != nil {
		r.native("file_open", "CreateFileW", err, nil)
		return syscall.InvalidHandle, info, false
	}
	if err := syscall.GetFileInformationByHandle(handle, &info); err != nil {
		r.native("file_metadata", "GetFileInformationByHandle", err, nil)
		syscall.CloseHandle(handle)
		return syscall.InvalidHandle, info, false
	}
	isDirectory := info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0
	if isDirectory != directory || info.FileAttributes&0x400 != 0 {
		value := uint64(info.FileAttributes)
		r.note("file_kind", "GetFileInformationByHandle", nil, &value)
		syscall.CloseHandle(handle)
		return syscall.InvalidHandle, info, false
	}
	return handle, info, true
}

type windowsResourceHandle struct {
	handle     syscall.Handle
	diagnostic *volumeDiagnosticRecorder
}

func (h windowsResourceHandle) Close()             { syscall.CloseHandle(h.handle) }
func (h windowsResourceHandle) VolumeGUID() string { return heldVolume(h.handle, h.diagnostic) }
func (h windowsResourceHandle) Identity() (string, bool) {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h.handle, &info); err != nil {
		h.diagnostic.native("file_metadata", "GetFileInformationByHandle", err, nil)
		return "", false
	}
	return fmt.Sprintf("%08x/%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), true
}
func nativeVolumeOps(r *volumeDiagnosticRecorder) resourceVolumeOps {
	return resourceVolumeOps{failed: r.failed, localVolume: func(path string) string { return localFixedVolume(path, r) }, open: func(path string) (resourceVolumeHandle, bool) {
		handle, _, ok := openResourceFile(path, r)
		if !ok {
			return nil, false
		}
		return windowsResourceHandle{handle: handle, diagnostic: r}, true
	}, counters: func(guid string) (uint64, uint64, uint64, bool) {
		input, err := syscall.UTF16PtrFromString(guid)
		if err != nil {
			r.note("counter_path_encoding", "", nil, nil)
			return 0, 0, 0, false
		}
		if err := resourceGetDiskFreeSpace.Find(); err != nil {
			r.native("api_lookup", "GetDiskFreeSpaceExW", err, nil)
			return 0, 0, 0, false
		}
		var available, total, free uint64
		ok, _, err := resourceGetDiskFreeSpace.Call(uintptr(unsafe.Pointer(input)), uintptr(unsafe.Pointer(&available)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&free)))
		if ok == 0 {
			r.native("counter", "GetDiskFreeSpaceExW", err, nil)
		}
		return available, total, free, ok != 0
	}}
}

func observeNativeResource(request resourceNativeRequest) (resourceNativeResponse, bool) {
	if request.Operation == "performance" {
		var info nativePerformanceInfo
		info.CB = uint32(unsafe.Sizeof(info))
		if err := resourceGetPerformanceInfo.Find(); err != nil {
			r := &volumeDiagnosticRecorder{}
			r.native("performance_api_lookup", "GetPerformanceInfo", err, nil)
			return resourceNativeResponse{Diagnostic: r.first}, false
		}
		ok, _, nativeErr := resourceGetPerformanceInfo.Call(uintptr(unsafe.Pointer(&info)), uintptr(info.CB))
		if ok == 0 {
			r := &volumeDiagnosticRecorder{}
			r.native("performance_counter", "GetPerformanceInfo", nativeErr, nil)
			return resourceNativeResponse{Diagnostic: r.first}, false
		}
		return resourceNativeResponse{Pages: &performancePages{PageSize: uint64(info.PageSize), PhysicalAvailable: uint64(info.PhysicalAvailable), CommitLimit: uint64(info.CommitLimit), CommitTotal: uint64(info.CommitTotal)}, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano)}, true
	}
	if request.Operation != "volume" || (request.Kind != "pagefile" && request.Kind != "configured_wsl_vhd") {
		return resourceNativeResponse{Diagnostic: &ResourceDiagnostic{Stage: "request_validation"}}, false
	}
	if request.Kind == "configured_wsl_vhd" {
		if request.VHD == nil || !validVHDBacking(*request.VHD) || request.VHD.Path != request.Path {
			return resourceNativeResponse{Diagnostic: &ResourceDiagnostic{Stage: "vhd_input_validation"}}, false
		}
		if currentResourceSID() != request.VHD.ExpectedAccountSID {
			return resourceNativeResponse{Diagnostic: &ResourceDiagnostic{Stage: "owner_sid"}}, false
		}
	}
	diagnostic := &volumeDiagnosticRecorder{}
	ops := nativeVolumeOps(diagnostic)
	reader := readBoundResourceVolume
	if request.Kind == "pagefile" {
		if request.Source != "Win32_PageFileUsage.Name" || !IsResourcePagefilePath(request.Path) || !validResourceTime(request.BindingObservedAt, time.Now()) {
			return resourceNativeResponse{Diagnostic: &ResourceDiagnostic{Stage: "pagefile_source_validation"}}, false
		}
		ops.open = func(path string) (resourceVolumeHandle, bool) {
			handle, _, ok := openResourceVolumeRoot(path, diagnostic)
			if !ok {
				return nil, false
			}
			return windowsResourceHandle{handle: handle, diagnostic: diagnostic}, true
		}
		reader = readAssociatedResourceVolume
	}
	actual, available, total, free, ok := reader(request.Path, ops)
	if !ok {
		return resourceNativeResponse{Diagnostic: diagnostic.first}, false
	}
	if request.VHD != nil && currentResourceSID() != request.VHD.ExpectedAccountSID {
		return resourceNativeResponse{Diagnostic: &ResourceDiagnostic{Stage: "owner_sid_after"}}, false
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	result := unknownBackingVolume(request.Kind, request.Path, request.Source, "")
	result.VolumePath = actual
	result.IdentityScope = "retained_file"
	if request.Kind == "pagefile" {
		result.IdentityScope = "cim_path_os_volume"
		result.BindingObservedAt = request.BindingObservedAt
	}
	result.AvailableToCallerBytes = currentResource("GetDiskFreeSpaceExW caller available", at, available)
	result.TotalFreeBytes = currentResource("GetDiskFreeSpaceExW volume free", at, free)
	result.TotalBytesForCaller = currentResource("GetDiskFreeSpaceExW caller total (quota adjusted)", at, total)
	return resourceNativeResponse{Volume: &result}, true
}
func (o *windowsOps) ObserveResources(parent context.Context) WindowsResources {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	result := unknownWindowsResources()
	native, failed := readNativeResource(ctx, resourceNativeRequest{Operation: "performance"})
	result.CleanupFailed = failed
	if native.Pages != nil && validResourceTime(native.ObservedAt, time.Now()) {
		applyPerformancePages(&result, *native.Pages, native.ObservedAt)
	}
	if failed {
		return result
	}
	data, failed := readResourceCIM(ctx)
	result.CleanupFailed = failed
	applyCIMResourceLines(&result, data, time.Now())
	if failed {
		return result
	}
	readVolume := func(request resourceNativeRequest) {
		response, failed := readNativeResource(ctx, request)
		result.CleanupFailed = result.CleanupFailed || failed
		result.BackingVolumes = append(result.BackingVolumes, nativeVolumeObservation(request, response))
	}
	if result.PagefileUsage.Value != nil {
		for _, pagefile := range *result.PagefileUsage.Value {
			if result.CleanupFailed {
				break
			}
			readVolume(resourceNativeRequest{Operation: "volume", Kind: "pagefile", Path: pagefile.Name, Source: "Win32_PageFileUsage.Name", BindingObservedAt: result.PagefileUsage.ObservedAt})
		}
	}
	if o.cfg.VHDBacking == nil {
		result.BackingVolumes = append(result.BackingVolumes, unknownBackingVolume("configured_wsl_vhd", "", "not supplied", "no qualified VHD backing input for target account"))
	} else if !result.CleanupFailed {
		binding := *o.cfg.VHDBacking
		readVolume(resourceNativeRequest{Operation: "volume", Kind: "configured_wsl_vhd", Path: binding.Path, Source: binding.SourceRef, VHD: &binding})
	}
	return result
}
