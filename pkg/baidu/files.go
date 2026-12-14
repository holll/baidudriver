package baidu

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

type File struct {
	ID   string
	Name string
	Dir  bool
	Size int64
	MD5  string // optional, never used as an authorization or identity proof
}

type metadata struct {
	ID    json.Number `json:"fs_id"`
	Path  string      `json:"path"`
	Name  string      `json:"server_filename"`
	IsDir *int        `json:"isdir"`
	Size  *int64      `json:"size"`
	MD5   string      `json:"md5"`
}

func validPath(p string) bool {
	return path.IsAbs(p) && path.Clean(p) == p && utf8.ValidString(p) && !strings.ContainsAny(p, "\\\x00\r\n")
}

// Netdisk sometimes transforms the 10th character and permutes the nibbles
// of the MD5 field. Only accept the two recognized encodings.
func digest(s string) string {
	s = strings.ToLower(s)
	if len(s) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(s); err == nil {
		return s
	}
	if s[9] < 'g' || s[9] > 'v' {
		return ""
	}
	const digits = "0123456789abcdef"
	var b [32]byte
	for i := range len(s) {
		n := strings.IndexByte(digits, s[i])
		if i == 9 {
			n = int(s[i] - 'g')
		}
		if n < 0 {
			return ""
		}
		b[i^8] = digits[n^(i&15)]
	}
	return string(b[:])
}

// List reads every page. Duplicate names/IDs indicate ambiguity or a shifting
// page window; fail closed rather than treating files as missing.
func (c *Client) List(ctx context.Context, dir string) ([]File, error) {
	if !validPath(dir) {
		return nil, errors.New("百度网盘目录须为规范绝对路径")
	}
	const limit = 1000
	files := []File{}
	ids, names := map[string]bool{}, map[string]bool{}
	for {
		var page struct {
			List []metadata `json:"list"`
		}
		q := url.Values{"dir": {dir}, "order": {"name"}, "page": {strconv.Itoa(1 + len(files)/limit)}, "num": {strconv.Itoa(limit)}, "clienttype": {"0"}, "desc": {"0"}}
		if err := c.call(ctx, panAPI+"list", q, nil, &page); err != nil {
			return nil, err
		}
		if page.List == nil || len(page.List) > limit {
			return nil, ErrResponse
		}
		for _, m := range page.List {
			id, err := m.ID.Int64()
			if err != nil || id <= 0 || m.IsDir == nil || (*m.IsDir != 0 && *m.IsDir != 1) || m.Size == nil || *m.Size < 0 || !validPath(m.Path) || path.Dir(m.Path) != dir || path.Base(m.Path) != m.Name || m.Path == "/" || ids[m.ID.String()] || names[m.Name] {
				return nil, ErrResponse
			}
			ids[m.ID.String()] = true
			names[m.Name] = true
			f := File{ID: m.ID.String(), Name: m.Name, Dir: *m.IsDir == 1, Size: *m.Size}
			if !f.Dir {
				f.MD5 = digest(m.MD5)
			}
			files = append(files, f)
		}
		if len(page.List) < limit {
			return files, nil
		}
	}
}

func (c *Client) Stat(ctx context.Context, p string) (File, error) {
	if !validPath(p) {
		return File{}, errors.New("百度网盘路径不合法")
	}
	if p == "/" {
		return File{ID: "0", Name: "/", Dir: true}, nil
	}
	files, err := c.List(ctx, path.Dir(p))
	if err != nil {
		return File{}, err
	}
	for _, f := range files {
		if f.Name == path.Base(p) {
			return f, nil
		}
	}
	return File{}, ErrNotFound
}

// Mkdir creates missing components but never replaces an existing object.
func (c *Client) Mkdir(ctx context.Context, p string) error {
	if !validPath(p) {
		return errors.New("百度网盘目录不合法")
	}
	if p == "/" {
		return nil
	}
	dir := "/"
	for _, name := range strings.Split(p[1:], "/") {
		dir = path.Join(dir, name)
		f, err := c.Stat(ctx, dir)
		if err == nil {
			if !f.Dir {
				return ErrConflict
			}
			continue
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		var out metadata
		q := url.Values{"method": {"mkdir"}, "app_id": {panApp}, "path": {dir}}
		if err = c.call(ctx, pcsAPI, q, url.Values{}, &out); err != nil {
			return err
		}
		if out.Path != dir || out.IsDir == nil || *out.IsDir != 1 {
			return ErrResponse
		}
	}
	return nil
}
