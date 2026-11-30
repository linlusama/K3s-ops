//go:build !windows

package mcpbridge

import "os"

func secureCredentialFile(f *os.File) error { return f.Chmod(0600) }
