// Package baidu accesses a personal Baidu Netdisk account through its Web and
// PCS APIs. The caller provides an existing Cookie and owns its lifetime.
package baidu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	panAPI = "https://pan.baidu.com/api/"
	pcsAPI = "https://pcs.baidu.com/rest/2.0/pcs/file"
	// Public PCS protocol parameter; no developer application or secret is used.
	panApp    = "250528"
	uploadAPI = "https://d.pcs.baidu.com/rest/2.0/pcs/superfile2"
)

var (
	ErrNotFound = errors.New("百度网盘路径不存在")
	ErrConflict = errors.New("百度网盘目标已存在，未覆盖")
	ErrAuth     = errors.New("百度网盘会话无效或受限，请在官方客户端检查登录状态并更新 Cookie")
	ErrResponse = errors.New("百度网盘响应异常")
)

type Client struct {
	cookie string
	http   *http.Client
}

func New(cookie string) *Client { return NewWithTransport(cookie, nil) }

// NewWithTransport routes metadata and data through the same transport. A nil
// transport selects the normal Go default, including environment proxies.
func NewWithTransport(cookie string, transport http.RoundTripper) *Client {
	if transport == nil {
		transport = http.DefaultTransport
	}
	if t, ok := transport.(*http.Transport); ok && t.ResponseHeaderTimeout == 0 {
		tr := t.Clone()
		tr.ResponseHeaderTimeout = 45 * time.Second
		transport = tr
	}
	c := &Client{http: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if strings.ContainsAny(cookie, "\r\n\x00") {
		return c
	}
	cookie = strings.TrimSpace(cookie)
	// Reject ambiguous session identities rather than choosing the first one.
	values, err := http.ParseCookie(strings.TrimSuffix(cookie, ";"))
	if err != nil {
		return c
	}
	seen := map[string]bool{}
	for _, v := range values {
		if v.Name == "BDUSS" || v.Name == "STOKEN" {
			if seen[v.Name] || v.Value == "" {
				return c
			}
			seen[v.Name] = true
		}
	}
	if seen["BDUSS"] && seen["STOKEN"] {
		c.cookie = cookie
	}
	return c
}

// User.UK is the stable account identity, not a nickname.
type User struct {
	UK  json.Number `json:"uk"`
	VIP int         `json:"vip_type"`
}

func (c *Client) User(ctx context.Context) (User, error) {
	var data struct {
		Records []User `json:"records"`
	}
	if err := c.call(ctx, panAPI+"user/getinfo", url.Values{"need_selfinfo": {"1"}}, nil, &data); err != nil {
		return User{}, err
	}
	if len(data.Records) != 1 {
		return User{}, ErrResponse
	}
	u := data.Records[0]
	if id, err := u.UK.Int64(); err != nil || id <= 0 {
		return User{}, ErrResponse
	}
	return u, nil
}

func (c *Client) call(ctx context.Context, endpoint string, q, form url.Values, result any) error {
	if q == nil {
		q = make(url.Values)
	}

	var body io.Reader
	typ := ""
	if form != nil {
		body = strings.NewReader(form.Encode())
		typ = "application/x-www-form-urlencoded"
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	return c.request(ctx, endpoint, q, body, typ, result)
}

// Never return net/http's URL errors or API messages. Both may contain tokens.
func (c *Client) request(ctx context.Context, endpoint string, q url.Values, body io.Reader, contentType string, result any) error {
	if c.cookie == "" {
		return ErrAuth
	}

	verb := http.MethodGet
	if body != nil {
		verb = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, verb, endpoint+"?"+q.Encode(), body)
	if err != nil {
		return ErrResponse
	}
	req.Header.Set("User-Agent", "pan.baidu.com")
	req.Header.Set("Cookie", c.cookie)
	req.Header.Set("Referer", "https://pan.baidu.com/")
	if m, ok := body.(*uploadBody); ok {
		req.ContentLength = m.length
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return networkError(ctx)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return ErrAuth
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("百度网盘 %s HTTP %d", q.Get("method"), resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return networkError(ctx)
	}
	var status struct {
		Errno     *int        `json:"errno"`
		ErrorCode json.Number `json:"error_code"`
	}
	if json.Unmarshal(raw, &status) != nil {
		return ErrResponse
	}
	code := 0
	if status.Errno != nil {
		code = *status.Errno
	}
	if status.ErrorCode != "" && status.ErrorCode != "0" {
		n, e := status.ErrorCode.Int64()
		if e != nil {
			return ErrResponse
		}
		code = int(n)
	}
	switch code {
	case -6, -20, 110, 111, 31023, 31024, 31045:
		return ErrAuth
	case -9, 31066:
		return ErrNotFound
	case -8, 31061:
		return ErrConflict
	case 0:
	default:
		return fmt.Errorf("百度网盘 %s 错误码 %d", q.Get("method"), code)
	}
	if status.Errno == nil && strings.HasPrefix(endpoint, panAPI) {
		return ErrResponse
	}
	if json.Unmarshal(raw, result) != nil {
		return ErrResponse
	}
	return nil
}
func networkError(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New("百度网盘网络请求失败")
}
