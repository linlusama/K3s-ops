// ops-mcp is a local stdio adapter. Credentials and cluster access stay in Ops.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/term"
	"k3s-ops/backend/internal/mcpbridge"
)

var version = "1.2.0"

func main() {
	if e := run(os.Args[1:]); e != nil {
		fmt.Fprintln(os.Stderr, "ops-mcp:", e)
		os.Exit(1)
	}
}
func run(args []string) error {
	command := "serve"
	if len(args) > 0 {
		command = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	profile := fs.String("profile", mcpbridge.DefaultProfile(), "本人的配置文件路径")
	server := fs.String("server", "", "Ops HTTP 或 HTTPS 根地址")
	ca := fs.String("ca-file", "", "HTTPS 使用的公共 CA 文件（HTTP 不需要）")
	project := fs.String("project-dir", "", "可选的本地 Git 仓库，用于读取提交 SHA")
	tokenStdin := fs.Bool("token-stdin", false, "从标准输入读取 Token（自动化使用，不放命令参数）")
	if command == "version" {
		fmt.Fprintln(os.Stdout, version)
		return nil
	}
	if command == "help" || command == "--help" || command == "-h" {
		fmt.Fprintln(os.Stderr, "ops-mcp login --server http://HOST:18080\nops-mcp doctor | config | serve | logout | version\n所有命令支持 --profile；login 通过隐藏输入读取本人 Token。")
		return nil
	}
	if e := fs.Parse(args); e != nil {
		return e
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("不接受位置参数")
	}
	absolute, e := filepath.Abs(*profile)
	if e != nil {
		return e
	}
	*profile = absolute
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch command {
	case "login":
		if *server == "" {
			return fmt.Errorf("请指定 --server")
		}
		p := mcpbridge.Profile{Server: *server, TokenFile: filepath.Join(filepath.Dir(*profile), "token"), CAFile: *ca, ProjectDir: *project}
		if p.CAFile != "" {
			p.CAFile, e = filepath.Abs(p.CAFile)
			if e != nil {
				return e
			}
		}
		if p.ProjectDir != "" {
			p.ProjectDir, e = filepath.Abs(p.ProjectDir)
			if e != nil {
				return e
			}
		}
		var raw []byte
		if *tokenStdin {
			raw, e = io.ReadAll(io.LimitReader(os.Stdin, 1024))
		} else {
			if !term.IsTerminal(int(os.Stdin.Fd())) {
				return fmt.Errorf("请在终端中 login，或显式使用 --token-stdin")
			}
			fmt.Fprint(os.Stderr, "请输入本人 Ops Token（输入隐藏）：")
			raw, e = term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
		}
		if e != nil {
			return fmt.Errorf("无法读取 Token")
		}
		token := strings.TrimSpace(string(raw))
		c, e := mcpbridge.NewClient(p, token)
		for i := range raw {
			raw[i] = 0
		}
		if e != nil {
			return e
		}
		check, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		who, e := c.Call(check, "GET", "/whoami", nil, nil)
		if e != nil {
			return e
		}
		// Test remote identity before replacing the developer's existing profile.
		if e = mcpbridge.WritePrivate(p.TokenFile, []byte(token)); e != nil {
			return e
		}
		b, _ := json.MarshalIndent(p, "", "  ")
		if e = mcpbridge.WritePrivate(*profile, b); e != nil {
			return e
		}
		fmt.Fprintln(os.Stderr, "登录已验证；凭据已保存到本人的配置目录。")
		return printJSON(who)
	case "doctor":
		c, e := mcpbridge.FromProfile(*profile)
		if e != nil {
			return e
		}
		check, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		out, e := c.Call(check, "GET", "/whoami", nil, nil)
		if e != nil {
			return e
		}
		return printJSON(out)
	case "config":
		if _, e = mcpbridge.ReadProfile(*profile); e != nil {
			return e
		}
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		return printJSON(map[string]any{"mcpServers": map[string]any{"ops": map[string]any{"command": exe, "args": []string{"serve", "--profile", *profile}}}})
	case "logout":
		if c, e := mcpbridge.FromProfile(*profile); e == nil {
			check, cancel := context.WithTimeout(ctx, 15*time.Second)
			_, e = c.Call(check, "DELETE", "/token", nil, nil)
			cancel()
			if e != nil {
				fmt.Fprintln(os.Stderr, "服务端撤销未确认，请在 Ops 页面撤销 Token。")
			}
		}
		p, e := mcpbridge.ReadProfile(*profile)
		if e != nil {
			return e
		}
		if filepath.Clean(p.TokenFile) != filepath.Join(filepath.Dir(*profile), "token") {
			return fmt.Errorf("Token 文件路径异常，请手动检查配置")
		}
		if e = os.Remove(p.TokenFile); e != nil && !os.IsNotExist(e) {
			return e
		}
		if e = os.Remove(*profile); e != nil {
			return e
		}
		fmt.Fprintln(os.Stderr, "本机凭据已删除。若设备遗失，请同时在 Ops 页面撤销 Token。")
		return nil
	case "serve":
		c, e := mcpbridge.FromProfile(*profile)
		if e != nil {
			return e
		}
		return mcpbridge.ToolServer(c, version).Run(ctx, &mcp.StdioTransport{})
	default:
		return fmt.Errorf("未知命令 %q，执行 ops-mcp help 查看入口", command)
	}
}
func printJSON(v any) error {
	w := bufio.NewWriter(os.Stdout)
	e := json.NewEncoder(w).Encode(v)
	if e != nil {
		return e
	}
	return w.Flush()
}
