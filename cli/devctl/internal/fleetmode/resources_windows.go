//go:build windows

package fleetmode

import (
	"context"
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
func localFixedVolume(path string) string {
	if !validLocalWindowsPath(path) {
		return ""
	}
	if resourceGetDriveType.Find() != nil || resourceGetVolumePathName.Find() != nil || resourceGetVolumeName.Find() != nil {
		return ""
	}
	root, _ := syscall.UTF16PtrFromString(path[:3])
	kind, _, _ := resourceGetDriveType.Call(uintptr(unsafe.Pointer(root)))
	if kind != 3 {
		return ""
	} // DRIVE_FIXED: reject mapped/network roots before file open.
	input, _ := syscall.UTF16PtrFromString(path)
	mount := make([]uint16, 1024)
	ok, _, _ := resourceGetVolumePathName.Call(uintptr(unsafe.Pointer(input)), uintptr(unsafe.Pointer(&mount[0])), uintptr(len(mount)))
	if ok == 0 {
		return ""
	}
	kind, _, _ = resourceGetDriveType.Call(uintptr(unsafe.Pointer(&mount[0])))
	if kind != 3 {
		return ""
	}
	guid := make([]uint16, 128)
	ok, _, _ = resourceGetVolumeName.Call(uintptr(unsafe.Pointer(&mount[0])), uintptr(unsafe.Pointer(&guid[0])), uintptr(len(guid)))
	if ok == 0 {
		return ""
	}
	return volumeGUIDRoot(syscall.UTF16ToString(guid))
}
func heldVolume(handle syscall.Handle) string {
	if resourceGetFinalPath.Find() != nil {
		return ""
	}
	buffer := make([]uint16, 2048)
	n, _, _ := resourceGetFinalPath.Call(uintptr(handle), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), 1) // VOLUME_NAME_GUID
	if n == 0 || n >= uintptr(len(buffer)) {
		return ""
	}
	return volumeGUIDRoot(syscall.UTF16ToString(buffer))
}
func openResourceFile(path string) (syscall.Handle, syscall.ByHandleFileInformation, bool) {
	var info syscall.ByHandleFileInformation
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return syscall.InvalidHandle, info, false
	}
	handle, err := syscall.CreateFile(name, 0x80, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, 0x00200000, 0) // OPEN_REPARSE_POINT, metadata only.
	if err != nil {
		return syscall.InvalidHandle, info, false
	}
	if syscall.GetFileInformationByHandle(handle, &info) != nil || info.FileAttributes&(syscall.FILE_ATTRIBUTE_DIRECTORY|0x400) != 0 {
		syscall.CloseHandle(handle)
		return syscall.InvalidHandle, info, false
	}
	return handle, info, true
}

type windowsResourceHandle struct{ handle syscall.Handle }

func (h windowsResourceHandle) Close()             { syscall.CloseHandle(h.handle) }
func (h windowsResourceHandle) VolumeGUID() string { return heldVolume(h.handle) }
func (h windowsResourceHandle) Identity() (string, bool) {
	var info syscall.ByHandleFileInformation
	if syscall.GetFileInformationByHandle(h.handle, &info) != nil {
		return "", false
	}
	return fmt.Sprintf("%08x/%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), true
}
func nativeVolumeOps() resourceVolumeOps {
	return resourceVolumeOps{localVolume: localFixedVolume, open: func(path string) (resourceVolumeHandle, bool) {
		handle, _, ok := openResourceFile(path)
		if !ok {
			return nil, false
		}
		return windowsResourceHandle{handle}, true
	}, counters: func(guid string) (uint64, uint64, uint64, bool) {
		input, err := syscall.UTF16PtrFromString(guid)
		if err != nil || resourceGetDiskFreeSpace.Find() != nil {
			return 0, 0, 0, false
		}
		var available, total, free uint64
		ok, _, _ := resourceGetDiskFreeSpace.Call(uintptr(unsafe.Pointer(input)), uintptr(unsafe.Pointer(&available)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&free)))
		return available, total, free, ok != 0
	}}
}
func observeNativeResource(request resourceNativeRequest) (resourceNativeResponse, bool) {
	if request.Operation == "performance" {
		var info nativePerformanceInfo
		info.CB = uint32(unsafe.Sizeof(info))
		if resourceGetPerformanceInfo.Find() != nil {
			return resourceNativeResponse{}, false
		}
		ok, _, _ := resourceGetPerformanceInfo.Call(uintptr(unsafe.Pointer(&info)), uintptr(info.CB))
		if ok == 0 {
			return resourceNativeResponse{}, false
		}
		return resourceNativeResponse{Pages: &performancePages{PageSize: uint64(info.PageSize), PhysicalAvailable: uint64(info.PhysicalAvailable), CommitLimit: uint64(info.CommitLimit), CommitTotal: uint64(info.CommitTotal)}, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano)}, true
	}
	if request.Operation != "volume" || (request.Kind != "pagefile" && request.Kind != "configured_wsl_vhd") {
		return resourceNativeResponse{}, false
	}
	if request.Kind == "configured_wsl_vhd" {
		if request.VHD == nil || !validVHDBacking(*request.VHD) || request.VHD.Path != request.Path || currentResourceSID() != request.VHD.ExpectedAccountSID {
			return resourceNativeResponse{}, false
		}
	}
	actual, available, total, free, ok := readBoundResourceVolume(request.Path, nativeVolumeOps())
	if !ok {
		return resourceNativeResponse{}, false
	}
	if request.VHD != nil && currentResourceSID() != request.VHD.ExpectedAccountSID {
		return resourceNativeResponse{}, false
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	result := unknownBackingVolume(request.Kind, request.Path, request.Source, "")
	result.VolumePath = actual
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
		unknown := unknownBackingVolume(request.Kind, request.Path, request.Source, "qualified local handle-bound volume unavailable")
		response, failed := readNativeResource(ctx, request)
		result.CleanupFailed = result.CleanupFailed || failed
		if response.Volume != nil {
			unknown = *response.Volume
		}
		result.BackingVolumes = append(result.BackingVolumes, unknown)
	}
	if result.PagefileUsage.Value != nil {
		for _, pagefile := range *result.PagefileUsage.Value {
			if result.CleanupFailed {
				break
			}
			readVolume(resourceNativeRequest{Operation: "volume", Kind: "pagefile", Path: pagefile.Name, Source: "Win32_PageFileUsage.Name"})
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
