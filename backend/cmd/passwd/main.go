// passwd —— 生成/更新登录账号的 bcrypt 哈希，写入 accounts.yaml。
// 密码只在此刻的终端中出现，不落明文文件。
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

type user struct {
	Username     string `yaml:"username"`
	DisplayName  string `yaml:"displayName"`
	PasswordHash string `yaml:"passwordHash"`
	Role         string `yaml:"role"`
}

type accountsFile struct {
	Users []user `yaml:"users"`
}

func main() {
	username := flag.String("username", "", "用户名（默认 admin）")
	displayName := flag.String("display-name", "管理员", "显示名")
	role := flag.String("role", "admin", "角色 admin|operator|viewer")
	out := flag.String("out", "../config/accounts.yaml", "目标 accounts.yaml 路径")
	stdinMode := flag.Bool("stdin", false, "从 stdin 读一行密码（非交互，脚本/部署用）")
	flag.Parse()
	if *username == "" {
		*username = "admin"
	}

	var password []byte
	if *stdinMode {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			fatal("从 stdin 读取密码失败: %v", err)
		}
		password = []byte(strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"))
	} else {
		fmt.Printf("为用户 %s 设置密码（输入不回显）: ", *username)
		b1, err := term.ReadPassword(int(syscall.Stdin))
		fmt.Println()
		if err != nil {
			fatal("读取密码失败: %v", err)
		}
		fmt.Print("再次输入确认: ")
		b2, err := term.ReadPassword(int(syscall.Stdin))
		fmt.Println()
		if err != nil {
			fatal("读取密码失败: %v", err)
		}
		if string(b1) != string(b2) {
			fatal("两次输入不一致")
		}
		password = b1
	}
	if len(password) < 8 {
		fatal("密码至少 8 位")
	}

	hash, err := bcrypt.GenerateFromPassword(password, bcrypt.DefaultCost)
	if err != nil {
		fatal("生成哈希失败: %v", err)
	}

	af := accountsFile{}
	if raw, err := os.ReadFile(*out); err == nil {
		if err := yaml.Unmarshal(raw, &af); err != nil {
			fatal("解析现有 %s 失败: %v", *out, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		fatal("读取 %s 失败: %v", *out, err)
	}
	replaced := false
	for i := range af.Users {
		if af.Users[i].Username == *username {
			af.Users[i].PasswordHash = string(hash)
			af.Users[i].DisplayName = *displayName
			af.Users[i].Role = *role
			replaced = true
		}
	}
	if !replaced {
		af.Users = append(af.Users, user{Username: *username, DisplayName: *displayName, PasswordHash: string(hash), Role: *role})
	}

	data, err := yaml.Marshal(&af)
	if err != nil {
		fatal("序列化失败: %v", err)
	}
	if err := os.WriteFile(*out, data, 0o600); err != nil {
		fatal("写入 %s 失败: %v", *out, err)
	}
	fmt.Printf("已写入 %s（用户 %s，%s）\n", *out, *username, ternary(replaced, "更新", "新增"))
}

func fatal(format string, args ...any) {
	fmt.Fprintln(os.Stderr, "错误: "+fmt.Sprintf(format, args...))
	os.Exit(1)
}

func ternary(b bool, t, f string) string {
	if b {
		return t
	}
	return f
}
