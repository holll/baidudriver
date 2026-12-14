// Command baidudriver operates independently of CloudMove's encrypted vault.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/holll/baidudriver/pkg/baidu"
)

const usage = `baidudriver · 百度网盘（JSON 输出）
  login --stdin                验证并保存自己的 Cookie（从管道读取）
  logout                       清除本机 CLI 会话
  whoami                       查询网盘身份
  ls [远端目录]                默认列出根目录
  info /路径                   查询详情
  mkdir /目录                  递归建目录
  download /文件 本地文件      下载，不覆盖
  upload 本地文件 /目录        上传，保留文件名
也可设置 BAIDUDRIVER_COOKIE 临时使用，BAIDUDRIVER_PROXY 配置代理。`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func route(raw string) (http.RoundTripper, error) {
	if raw == "" {
		return http.DefaultTransport, nil
	}
	invalid := errors.New("BAIDUDRIVER_PROXY 格式错误，需 HTTP、HTTPS、SOCKS5、SOCKS5H 地址或 direct")
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, invalid
	}
	t := base.Clone()
	t.Proxy = nil
	if raw == "direct" {
		return t, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || strings.ContainsAny(raw, "?#\t \r\n") || strings.HasSuffix(u.Host, ":") || u.Path != "" && u.Path != "/" {
		return nil, invalid
	}
	if port := u.Port(); port != "" {
		if n, e := strconv.ParseUint(port, 10, 16); e != nil || n == 0 {
			return nil, invalid
		}
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		t.Proxy = http.ProxyURL(u)
	default:
		return nil, invalid
	}
	return t, nil
}
func save(file, cookie string) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return errors.New("请确保 CLI 配置目录私有且不是符号链接")
	}
	f, err := os.CreateTemp(dir, ".login-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(cookie)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), file)
}
func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" || args[0] == "-h" {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	op, params := args[0], args[1:]
	if op == "ls" && len(params) == 0 {
		params = []string{"/"}
	}
	arity, ok := map[string]int{"login": 1, "logout": 0, "whoami": 0, "ls": 1, "info": 1, "mkdir": 1, "download": 2, "upload": 2}[op]
	if !ok || len(params) != arity || op == "login" && params[0] != "--stdin" {
		return errors.New(usage)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	file := filepath.Join(home, ".baidudriver", "cookie")
	encode := json.NewEncoder(out).Encode
	done := map[string]bool{"success": true}
	if op == "logout" {
		if err = os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return encode(done)
	}
	rt, err := route(os.Getenv("BAIDUDRIVER_PROXY"))
	if err != nil {
		return err
	}
	cookie := strings.TrimSpace(os.Getenv("BAIDUDRIVER_COOKIE"))
	if op == "login" {
		if f, ok := in.(*os.File); ok {
			if st, e := f.Stat(); e != nil || st.Mode()&os.ModeCharDevice != 0 {
				return errors.New("请使用管道或文件输入，避免在终端回显 Cookie")
			}
		}
		data, e := io.ReadAll(io.LimitReader(in, 32769))
		if e != nil || len(data) > 32768 {
			return errors.New("无法读取 Cookie 或超出 32 KiB")
		}
		cookie = strings.TrimSpace(string(data))
	} else if cookie == "" {
		fi, e := os.Lstat(file)
		if e != nil || !fi.Mode().IsRegular() || runtime.GOOS != "windows" && fi.Mode().Perm()&0077 != 0 {
			return errors.New("请先用 login --stdin 登录或设置 BAIDUDRIVER_COOKIE，并检查配置文件权限")
		}
		data, e := os.ReadFile(file)
		if e != nil {
			return e
		}
		cookie = strings.TrimSpace(string(data))
	}
	if cookie == "" || strings.ContainsAny(cookie, "\r\n\x00") {
		return errors.New("需要单行百度网盘 Cookie")
	}
	c := baidu.NewWithTransport(cookie, rt)
	var result any = done
	switch op {
	case "login":
		if _, err = c.User(ctx); err == nil {
			err = save(file, cookie)
		}
	case "whoami":
		result, err = c.User(ctx)
	case "ls":
		result, err = c.List(ctx, params[0])
	case "info":
		result, err = c.Stat(ctx, params[0])
	case "mkdir":
		err = c.Mkdir(ctx, params[0])
	case "download":
		err = c.Download(ctx, params[0], params[1])
	case "upload":
		err = c.Upload(ctx, params[0], params[1])
	}
	if err != nil {
		return err
	}
	return encode(result)
}
