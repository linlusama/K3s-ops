// Package webfs 内嵌前端构建产物（单二进制部署）。
// 构建流程：make build-linux 会先把 frontend/dist 拷贝到本目录的 web/ 下再编译。
package webfs

import (
	"embed"
	"io/fs"
)

//go:embed all:web
var embedded embed.FS

// Embedded 返回前端静态文件子系统；无 index.html 时返回空的只读 FS。
func Embedded() fs.FS {
	sub, err := fs.Sub(embedded, "web")
	if err != nil {
		return emptyFS{}
	}
	return sub
}

type emptyFS struct{}

func (emptyFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }
