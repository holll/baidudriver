# baidudriver

百度网盘个人 Go SDK + 独立 CLI。仅使用 Go 1.25+ 标准库。用本人已登录的百度网盘 Cookie 调用 Web / PCS 接口，不需要开放平台应用 ID、密钥、授权服务或 OpenList 服务。与 CloudMove 的账号库相互独立。

## 安装

按需选择 Go SDK 或独立 CLI，二者无需同时安装：

```sh
go get github.com/holll/baidudriver/pkg/baidu@v0.1.0
go install github.com/holll/baidudriver/cmd/baidudriver@v0.1.0
```

## CLI

```sh
go build -trimpath -o baidudriver ./cmd/baidudriver
# 从受保护的单行文件输入 Cookie；不要直接把 Cookie 写进命令参数
./baidudriver login --stdin < /path/to/private-cookie
./baidudriver whoami
./baidudriver ls /
./baidudriver info '/文档/样本.txt'
./baidudriver mkdir /备份
./baidudriver download '/文档/样本.txt' ./样本.txt
./baidudriver upload ./样本.txt /备份
./baidudriver logout
```

- 输入 pan.baidu.com 的完整 Cookie 值（不含 `Cookie:` 前缀），必须包含 `BDUSS` 和 `STOKEN`。它等同于登录凭据，不要发给他人。不要使用他人的账号或凭据。出现风控请在官方客户端确认，不要连续重试。
- 验证成功后 CLI 保存到 `~/.baidudriver/cookie`，Unix 目录 0700、文件 0600，**不是加密存储**；`logout` 仅清除 CLI 本机文件。设置 `BAIDUDRIVER_COOKIE` 时优先临时使用该值，不写入文件。请从可信密钥管理器注入，用完取消设置。
- 可选 `BAIDUDRIVER_PROXY=http://127.0.0.1:7890`，也支持 HTTPS、SOCKS5、SOCKS5H；`direct` 不经过系统代理，未设置跟随 Go 默认环境。成功输出 JSON，错误输出至 stderr 并返回非零状态。

## Go SDK

```go
import "github.com/holll/baidudriver/pkg/baidu"

client := baidu.New(cookie) // 自定义网络：baidu.NewWithTransport(cookie, transport)
user, err := client.User(ctx)
if err != nil { return err }
_ = user.UK
files, err := client.List(ctx, "/")
if err != nil { return err }
_ = files
```

- 文件路径采用 POSIX 绝对路径，除根目录外，末尾不附加 `/`。`List` 翻页，`Stat` 精确匹配，`Mkdir` 递归建目录。
- `Download(ctx, remote, local)` 排他创建文件并检查大小及可识别的 MD5。需要自行处理进度时使用 `req, client, err := c.DownloadRequest(ctx, remote)`，由调用者执行 `client.Do(req)`、关闭响应体并校验文件。`req.URL` 只是下载地址，访问时仍需要它携带的请求头。请使用返回的客户端以保留代理和重定向策略。不要记录请求、完整 URL、原始 HTTP 错误或 Cookie。
- `Upload(ctx, local, dir)` 保留文件名，父目录必须存在，遇重名停止。`UploadWithProgress(ctx, local, dir, func(n int64) {...})` 回调提供累计提交给传输层的文件字节数，不包含分片封装、哈希预读和已复用的数据。不要阻塞回调。上传后仍需复查远端结果；响应不明确时不要盲目重放。
- 仅面向个人使用，非官方接口和权限可能变化；实际速度、下载域名、分片大小和文件限制以服务端为准。未实现删除、自动重登或分片级续传。

## 参考与测试

以 [BaiduPCS-Go](https://github.com/qjfoidnh/BaiduPCS-Go) 的个人 Cookie 方式为参考；[OpenList 百度网盘驱动](https://github.com/OpenListTeam/OpenList/tree/main/drivers/baidu_netdisk) 用来对照文件和分片语义。当前 SDK 不使用开放平台授权流程。

```sh
go test -race -cover ./...
go vet ./...
```

测试使用模拟 HTTP 传输和临时文件，未使用真实账号。接口权限、真实下载域名、会员限制、空文件上传和实际转存效果仍需在独立测试目录联调。
