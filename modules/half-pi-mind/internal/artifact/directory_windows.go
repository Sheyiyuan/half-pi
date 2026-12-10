//go:build windows

package artifact

import "os"

// Windows 不支持用 os.File.Sync 刷新目录句柄；上传文件本身仍在重命名前刷新。
func syncDirectory(*os.Root, string) error {
	return nil
}
