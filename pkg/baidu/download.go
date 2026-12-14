package baidu

import (
	"context"
	"crypto/md5"
	"encoding/hex"

	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

func trusted(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "pcs.baidu.com" || strings.HasSuffix(host, ".pcs.baidu.com") || strings.HasSuffix(host, ".baidupcs.com")
}

// DownloadRequest exposes the URL and required headers without starting the
// transfer. Use the returned client to preserve routing and redirect policy.
// The request contains a session Cookie; never log or serialize it.
func (c *Client) DownloadRequest(ctx context.Context, remote string) (*http.Request, *http.Client, error) {
	if c.cookie == "" {
		return nil, nil, ErrAuth
	}
	if !validPath(remote) || remote == "/" {
		return nil, nil, errors.New("百度网盘文件路径不合法")
	}
	q := url.Values{"method": {"download"}, "app_id": {panApp}, "path": {remote}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pcsAPI+"?"+q.Encode(), nil)
	if err != nil {
		return nil, nil, ErrResponse
	}
	req.Header.Set("User-Agent", "pan.baidu.com")
	req.Header.Set("Cookie", c.cookie)
	req.Header.Set("Accept-Encoding", "identity")
	client := *c.http
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || !trusted(req.URL) {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Referer")
		// CDN URLs are signed. Do not forward the original browser session.
		req.Header.Del("Cookie")
		return nil
	}
	return req, &client, nil
}

// Download creates an exclusive local file and removes it on failed transfers.
func (c *Client) Download(ctx context.Context, remote, local string) (err error) {
	f, err := c.Stat(ctx, remote)
	if err != nil {
		return err
	}
	if f.Dir {
		return errors.New("不能下载目录为单个文件")
	}
	dst, err := os.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := dst.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(local)
		}
	}()
	req, client, err := c.DownloadRequest(ctx, remote)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return networkError(ctx)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("百度网盘下载 HTTP %d", res.StatusCode)
	}
	if res.ContentLength >= 0 && res.ContentLength != f.Size {
		return errors.New("百度网盘下载长度不匹配")
	}
	h := md5.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(res.Body, f.Size+1))
	if err != nil {
		return networkError(ctx)
	}
	if n != f.Size || (f.MD5 != "" && hex.EncodeToString(h.Sum(nil)) != f.MD5) {
		return errors.New("百度网盘下载大小或 MD5 校验失败")
	}
	return dst.Sync()
}
