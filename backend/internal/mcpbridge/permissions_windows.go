package mcpbridge

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

// NTFS ignores Unix mode bits. Remove inherited grants from the new empty
// temporary file and allow only the current Windows SID before writing a PAT.
func secureCredentialFile(f *os.File) error {
	u, e := user.Current()
	if e != nil || !strings.HasPrefix(u.Uid, "S-1-") {
		return fmt.Errorf("无法确认 Windows 本人身份，凭据未保存")
	}
	systemRoot := os.Getenv("SystemRoot")
	if systemRoot == "" {
		return fmt.Errorf("Windows 系统目录未知，凭据未保存")
	}
	cmd := exec.Command(filepath.Join(systemRoot, "System32", "icacls.exe"), f.Name(), "/inheritance:r", "/grant:r", "*"+u.Uid+":(F)")
	if _, e = cmd.CombinedOutput(); e != nil {
		return fmt.Errorf("无法为凭据设置本人专属 Windows 文件权限，凭据未保存")
	}
	return nil
}
