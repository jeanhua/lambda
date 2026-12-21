//go:build windows

package platform

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"

	"github.com/jeanhua/lambda/internal/core"
)

// UserEnvApplier updates the current user's environment in HKCU\Environment.
type UserEnvApplier struct{}

func readRegistryString(key registry.Key, name string) (string, uint32, bool, error) {
	n, typ, err := key.GetValue(name, nil)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", 0, false, nil
		}
		return "", 0, false, err
	}
	if n <= 0 {
		return "", typ, true, nil
	}
	buf := make([]byte, n)
	_, typ, err = key.GetValue(name, buf)
	if err != nil {
		return "", 0, false, err
	}
	switch typ {
	case registry.SZ, registry.EXPAND_SZ:
		if len(buf)%2 != 0 {
			return "", typ, true, fmt.Errorf("注册表值 %s 不是有效的 UTF-16", name)
		}
		u16 := make([]uint16, len(buf)/2)
		for i := range u16 {
			u16[i] = binary.LittleEndian.Uint16(buf[i*2:])
		}
		return syscall.UTF16ToString(u16), typ, true, nil
	default:
		return "", typ, true, fmt.Errorf("注册表值 %s 类型不受支持: %d", name, typ)
	}
}

func writeRegistryString(key registry.Key, name, value string, typ uint32) error {
	if typ == registry.EXPAND_SZ || typ == 0 {
		return key.SetExpandStringValue(name, value)
	}
	return key.SetStringValue(name, value)
}

// Apply writes PATH and managed environment variables to HKCU\Environment,
// creates a JSON backup first and broadcasts WM_SETTINGCHANGE.
func (UserEnvApplier) Apply(ctx context.Context, paths core.Paths, update EnvUpdate) (EnvApplyResult, error) {
	if err := ctx.Err(); err != nil {
		return EnvApplyResult{}, err
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Environment`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return EnvApplyResult{}, fmt.Errorf("打开用户环境变量注册表失败: %w", err)
	}
	defer key.Close()

	before := map[string]string{}
	after := map[string]string{}

	currentPath, pathType, pathExists, err := readRegistryString(key, "Path")
	if err != nil {
		// Fall back to "PATH" spelling.
		currentPath, pathType, pathExists, err = readRegistryString(key, "PATH")
		if err != nil {
			return EnvApplyResult{}, err
		}
	}
	before["Path"] = currentPath
	var pathParts []string
	if pathExists && currentPath != "" {
		pathParts = strings.Split(currentPath, ";")
	}
	newParts := mergePathEntries(pathParts, update.PreviousPath, update.PathPrepend)
	newPath := strings.Join(newParts, ";")
	after["Path"] = newPath

	// HKCU\Environment only stores user-level PATH entries. A newly started
	// process also inherits machine-level PATH entries, which are only present
	// in the current process environment. Build the effective PATH from the
	// process PATH so the in-process overlay does not hide system-installed
	// tools until the application restarts.
	appliedBase := os.Getenv("PATH")
	if strings.TrimSpace(appliedBase) == "" {
		appliedBase = newPath
	}
	appliedPath := effectivePathAfterUpdate(appliedBase, update)

	// Capture original values for managed keys before overwriting.
	for k := range update.Set {
		val, _, exists, err := readRegistryString(key, k)
		if err != nil {
			return EnvApplyResult{}, err
		}
		if exists {
			before[k] = val
		} else {
			before[k] = ""
		}
	}

	for _, k := range update.Unset {
		if k == "" || k == "PATH" || k == "Path" {
			continue
		}
		if _, managed := update.Set[k]; managed {
			continue
		}
		val, _, exists, err := readRegistryString(key, k)
		if err != nil {
			return EnvApplyResult{}, err
		}
		if exists {
			before[k] = val
		} else {
			before[k] = ""
		}
	}

	backup := envBackup{
		Reason: update.Reason,
		Update: update,
		Before: before,
		After:  after,
	}
	backupPath, err := writeEnvBackup(paths, backup)
	if err != nil {
		return EnvApplyResult{}, fmt.Errorf("写入环境变量备份失败: %w", err)
	}

	if newPath != currentPath || !pathExists {
		if err := writeRegistryString(key, "Path", newPath, pathType); err != nil {
			return EnvApplyResult{}, fmt.Errorf("写入 PATH 失败: %w", err)
		}
	}
	keys := make([]string, 0, len(update.Set))
	for k := range update.Set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k == "PATH" || k == "Path" {
			continue
		}
		if err := key.SetStringValue(k, update.Set[k]); err != nil {
			return EnvApplyResult{}, fmt.Errorf("写入环境变量 %s 失败: %w", k, err)
		}
		after[k] = update.Set[k]
	}
	for _, k := range update.Unset {
		if k == "" || k == "PATH" || k == "Path" {
			continue
		}
		if _, managed := update.Set[k]; managed {
			continue
		}
		if err := key.DeleteValue(k); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return EnvApplyResult{}, fmt.Errorf("移除环境变量 %s 失败: %w", k, err)
		}
		after[k] = ""
	}
	broadcastEnvironmentChange()
	return EnvApplyResult{
		BackupPath:  backupPath,
		AppliedPath: appliedPath,
		Notes: []string{
			"用户环境变量已更新；已经打开的终端和应用需要重新启动才能读取新值。",
			"原始 PATH 与变量值已保存到环境备份 JSON 文件。",
		},
	}, nil
}

var procSendMessageTimeout = syscall.NewLazyDLL("user32.dll").NewProc("SendMessageTimeoutW")

func broadcastEnvironmentChange() {
	const (
		hwndBroadcast   = 0xffff
		wmSettingChange = 0x001A
		smtoAbortIfHung = 0x0002
	)
	envName, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	_, _, _ = procSendMessageTimeout.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(envName)),
		smtoAbortIfHung,
		5000,
		uintptr(unsafe.Pointer(&result)),
	)
}
