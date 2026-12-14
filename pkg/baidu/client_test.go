package baidu

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type mock func(*http.Request) (*http.Response, error)

func (m mock) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }
func respond(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}

const fakeCookie = "BDUSS=fake/secret+; STOKEN=test; BAIDUID=123"

func client(t *testing.T, fn func(*http.Request) *http.Response) *Client {
	t.Helper()
	return NewWithTransport(fakeCookie, mock(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.Header.Get("User-Agent") != "pan.baidu.com" {
			t.Fatal("untrusted request")
		}
		if strings.Contains(r.URL.String(), "secret") || r.URL.Query().Has("access_token") || (r.URL.Host != "cdn.baidupcs.com" && r.Header.Get("Cookie") != fakeCookie) {
			t.Fatal("missing authorization")
		}
		return fn(r), nil
	}))
}
func TestUser(t *testing.T) {
	for _, tc := range []struct {
		body string
		err  error
	}{{`{"errno":0,"records":[{"uk":9007199254740993}]}`, nil}, {`{"errno":110,"errmsg":"secret"}`, ErrAuth}, {`{"error_code":"111"}`, ErrAuth}, {`{"errno":0}`, ErrResponse}, {`{"uk":1}`, ErrResponse}} {
		u, e := client(t, func(r *http.Request) *http.Response {
			if r.URL.Path != "/api/user/getinfo" || r.URL.Query().Get("need_selfinfo") != "1" {
				t.Fatal("bad endpoint")
			}
			return respond(tc.body)
		}).User(t.Context())
		if !errors.Is(e, tc.err) || (e == nil && u.UK.String() != "9007199254740993") {
			t.Fatal(u, e)
		}
	}
	c := New(fakeCookie)
	c.http.Transport = mock(func(r *http.Request) (*http.Response, error) { return nil, errors.New(r.Header.Get("Cookie")) })
	if _, e := c.User(context.Background()); e == nil || strings.Contains(e.Error(), "secret") {
		t.Fatal(e)
	}
}
func TestPages(t *testing.T) {
	first := make([]string, 1000)
	for i := range first {
		first[i] = fmt.Sprintf(`{"fs_id":%d,"path":"/f%d","server_filename":"f%d","size":0,"isdir":0}`, i+1, i, i)
	}
	firstPage := `{"errno":0,"list":[` + strings.Join(first, ",") + `]}`
	c := client(t, func(r *http.Request) *http.Response {
		q := r.URL.Query()
		if q.Get("dir") != "/" || q.Get("num") != "1000" {
			t.Fatal("page request")
		}
		switch q.Get("page") {
		case "1":
			return respond(firstPage)
		case "2":
			return respond(`{"errno":0,"list":[{"fs_id":1001,"server_filename":"子目录","path":"/子目录","size":0,"isdir":1}]}`)
		default:
			t.Fatal("unstable pagination")
			return nil
		}
	})
	if f, e := c.Stat(t.Context(), "/子目录"); e != nil || !f.Dir || f.ID != "1001" {
		t.Fatal(f, e)
	}
	if _, e := c.Stat(t.Context(), "/missing"); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	if _, e := client(t, func(*http.Request) *http.Response { return respond(firstPage) }).List(t.Context(), "/"); !errors.Is(e, ErrResponse) {
		t.Fatal(e)
	}
	if _, e := client(t, func(*http.Request) *http.Response { return respond(`{"errno":-6}`) }).Stat(t.Context(), "/missing"); !errors.Is(e, ErrAuth) {
		t.Fatal(e)
	}
}
func TestMkdir(t *testing.T) {
	var names []string
	c := client(t, func(r *http.Request) *http.Response {
		if r.URL.Path == "/api/list" {
			return respond(`{"errno":0,"list":[]}`)
		}
		if r.Method != "POST" || r.URL.Query().Get("method") != "mkdir" {
			t.Fatal("unsafe mkdir")
		}
		names = append(names, r.URL.Query().Get("path"))
		return respond(`{"errno":0,"isdir":1,"path":"` + names[len(names)-1] + `"}`)
	})
	if e := c.Mkdir(t.Context(), "/a/b"); e != nil || strings.Join(names, ",") != "/a,/a/b" {
		t.Fatal(names, e)
	}
}

const single = `{"errno":0,"list":[{"fs_id":1,"path":"/f","server_filename":"f","size":3,"isdir":0,"md5":"900150983cd24fb0d6963f7d28e17f72"}]}`

func TestDownload(t *testing.T) {
	for _, data := range []string{"abc", "a", "bad"} {
		c := client(t, func(r *http.Request) *http.Response {
			if r.URL.Path == "/api/list" {
				return respond(single)
			}
			if r.URL.Path == "/rest/2.0/pcs/file" {
				if r.URL.Query().Get("method") != "download" || r.URL.Query().Get("path") != "/f" {
					t.Fatal("incorrect link")
				}
				res := respond("")
				res.StatusCode = 302
				res.Header.Set("Location", "https://cdn.baidupcs.com/data")
				return res
			}
			if r.Header.Get("Cookie") != "" || r.Referer() != "" || r.URL.RawQuery != "" {
				t.Fatal("credential forwarded")
			}
			return respond(data)
		})
		dest := filepath.Join(t.TempDir(), "f")
		err := c.Download(t.Context(), "/f", dest)
		if data != "abc" {
			if _, e := os.Stat(dest); err == nil || !os.IsNotExist(e) {
				t.Fatal(err, e)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if e := c.Download(t.Context(), "/f", dest); !os.IsExist(e) {
			t.Fatal(e)
		}
		if e := c.Upload(t.Context(), dest, "/"); !errors.Is(e, ErrConflict) {
			t.Fatal(e)
		}
	}
}
func TestUpload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	data := bytes.Repeat([]byte("a"), int(defaultBlock)+1)
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
	sums := []string{fmt.Sprintf("%x", md5.Sum(data[:defaultBlock])), fmt.Sprintf("%x", md5.Sum(data[defaultBlock:]))}
	raw, _ := json.Marshal(sums)
	for _, corrupt := range []bool{false, true} {
		var created bool
		c := client(t, func(r *http.Request) *http.Response {
			method := r.URL.Query().Get("method")
			if r.URL.Path == "/api/list" {
				return respond(`{"errno":0,"list":[]}`)
			}
			if method == "upload" {
				if r.URL.Query().Get("partseq") != "1" || r.URL.Query().Get("uploadid") != "session" {
					t.Fatal("wrong part")
				}
				f, _, err := r.FormFile("file")
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				b, _ := io.ReadAll(f)
				if string(b) != "a" {
					t.Fatal("wrong offset")
				}
				if corrupt {
					return respond(`{"md5":"invalid"}`)
				}
				return respond(`{"md5":"` + sums[1] + `"}`)
			}
			if r.PostFormValue("rtype") != "0" || r.PostFormValue("block_list") != string(raw) {
				t.Fatal("incorrect upload parameters")
			}
			if r.URL.Path == "/api/precreate" {
				return respond(`{"errno":0,"return_type":1,"uploadid":"session","block_list":[1]}`)
			}
			if r.URL.Path != "/api/create" || r.PostFormValue("uploadid") != "session" {
				t.Fatal("missing commit")
			}
			created = true
			return respond(`{"errno":0,"fs_id":2,"path":"/f","size":4194305,"isdir":0}`)
		})
		var sent int64
		if e := c.UploadWithProgress(t.Context(), path, "/", func(n int64) { sent = n }); sent != 1 || (e != nil) != corrupt || created == corrupt {
			t.Fatal(created, e)
		}
	}
}

func TestCookieAndDownloadRequest(t *testing.T) {
	for _, bad := range []string{"", "old-secret", "BDUSS=a", "STOKEN=b", "BDUSS=; STOKEN=a", "BDUSS=a; STOKEN=b; BDUSS=c", "BDUSS=a; STOKEN=b\r\nX: test"} {
		c := NewWithTransport(bad, mock(func(*http.Request) (*http.Response, error) { t.Fatal("invalid cookie sent"); return nil, nil }))
		if _, err := c.User(t.Context()); !errors.Is(err, ErrAuth) {
			t.Fatal("not rejected", err)
		}
		if _, _, err := c.DownloadRequest(t.Context(), "/f"); !errors.Is(err, ErrAuth) {
			t.Fatal("not rejected", err)
		}
	}
	for _, target := range []string{"http://pcs.baidu.com/a", "https://pcs.baidu.com.invalid/a", "https://evil@pcs.baidu.com/a", "https://pcs.baidu.com:1234/a"} {
		calls := 0
		c := client(t, func(r *http.Request) *http.Response {
			calls++
			res := respond("")
			res.StatusCode = 302
			res.Header.Set("Location", target)
			return res
		})
		req, h, err := c.DownloadRequest(t.Context(), "/a&b #中文.txt")
		if err != nil || calls != 0 || req.URL.Query().Get("path") != "/a&b #中文.txt" || req.URL.Query().Get("app_id") != "250528" {
			t.Fatal(err)
		}
		res, err := h.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if calls != 1 || res.StatusCode != 302 {
			t.Fatal("redirect accepted")
		}
	}
}

func TestProgressMultipart(t *testing.T) {
	data := bytes.Repeat([]byte("a"), int(defaultBlock)+100)
	name := filepath.Join(t.TempDir(), "large.bin")
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	var sent int64
	var calls, parts int
	c := client(t, func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/api/list":
			return respond(`{"errno":0,"list":[]}`)
		case "/api/precreate":
			return respond(`{"errno":0,"return_type":1,"uploadid":"123"}`)
		case "/rest/2.0/pcs/superfile2":
			if r.URL.Query().Get("partoffset") != fmt.Sprint(sent) {
				t.Fatal("bad offset")
			}
			parts++
			raw, err := io.ReadAll(r.Body)
			if err != nil || int64(len(raw)) != r.ContentLength {
				t.Fatal(err)
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			h := md5.New()
			if _, err = io.Copy(h, f); err != nil {
				t.Fatal(err)
			}
			return respond(fmt.Sprintf(`{"md5":"%x"}`, h.Sum(nil)))
		case "/api/create":
			return respond(fmt.Sprintf(`{"errno":0,"fs_id":1,"size":%d,"isdir":0,"path":"/large.bin"}`, len(data)))
		default:
			t.Fatal(r.URL.Path)
			return nil
		}
	})
	err := c.UploadWithProgress(t.Context(), name, "/", func(n int64) {
		calls++
		if n <= sent || n > int64(len(data)) {
			t.Fatal("bad progress", n)
		}
		sent = n
	})
	if err != nil || calls <= 2 || parts != 2 || sent != int64(len(data)) {
		t.Fatal(err, calls, sent, parts)
	}
}
