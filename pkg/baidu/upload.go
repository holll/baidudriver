package baidu

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBlock int64 = 4 << 20
	maxBlocks    int64 = 2048
)

func partSize(size int64) (int64, error) {
	for _, n := range []int64{defaultBlock, 16 << 20, 64 << 20} {
		if size <= n*maxBlocks {
			return n, nil
		}
	}
	return 0, errors.New("百度网盘文件超过分片限制")
}

func blocks(ctx context.Context, f *os.File, size, partSize int64) ([]string, error) {
	var sums []string
	for offset := int64(0); offset < size || offset == 0; offset += partSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sum := md5.New()
		if _, err := io.CopyN(sum, f, min(partSize, size-offset)); err != nil {
			return nil, err
		}
		sums = append(sums, fmt.Sprintf("%x", sum.Sum(nil)))
	}
	return sums, nil
}

// Only reads of file data contribute to progress. Multipart framing and the
// initial hash pass are excluded, and a block is never automatically retried.
type uploadBody struct {
	io.Reader
	length int64
}
type payload struct {
	r      io.Reader
	sent   int64
	report func(int64)
}

func (p *payload) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 && p.report != nil {
		p.sent += int64(n)
		p.report(p.sent)
	}
	return n, err
}
func (c *Client) sendBlock(ctx context.Context, remote, id string, index int, offset, sent int64, reader *io.SectionReader, want string, report func(int64)) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	_, err := m.CreateFormFile("file", path.Base(remote))
	if err != nil {
		return err
	}
	split := body.Len()
	if err = m.Close(); err != nil {
		return err
	}
	framing := body.Bytes()
	upload := &uploadBody{Reader: io.MultiReader(bytes.NewReader(framing[:split]), &payload{reader, sent, report}, bytes.NewReader(framing[split:])), length: reader.Size() + int64(len(framing))}
	q := url.Values{"partoffset": {strconv.FormatInt(offset, 10)}, "app_id": {panApp}, "method": {"upload"}, "type": {"tmpfile"}, "uploadid": {id}, "path": {remote}, "partseq": {strconv.Itoa(index)}}
	var resp struct {
		MD5 string `json:"md5"`
	}
	if err = c.request(ctx, uploadAPI, q, upload, m.FormDataContentType(), &resp); err != nil {
		return err
	}
	if !strings.EqualFold(resp.MD5, want) {
		return errors.New("百度网盘分片 MD5 不匹配")
	}
	return nil
}

// Upload preserves the basename, requires an existing remote directory and
// sets rtype=0 at both precreate and create (fail on duplicate, never overwrite).
func (c *Client) Upload(ctx context.Context, local, dir string) error {
	return c.UploadWithProgress(ctx, local, dir, nil)
}

// UploadWithProgress reports cumulative payload bytes consumed by the HTTP
// transport, not a confirmation of remote commit. Deduplicated blocks are not
// counted. The callback runs in the request body reader; it must not block.
func (c *Client) UploadWithProgress(ctx context.Context, local, dir string, report func(int64)) error {
	name := filepath.Base(local)
	remote := path.Join(dir, name)
	if !validPath(dir) || !validPath(remote) || path.Base(remote) != name || remote == "/" {
		return errors.New("百度网盘目标路径不合法")
	}
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("仅支持上传普通文件")
	}
	items, err := c.List(ctx, dir)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Name == name {
			return ErrConflict
		}
	}
	size := st.Size()
	n, err := partSize(size)
	if err != nil {
		return err
	}
	sums, err := blocks(ctx, f, size, n)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(sums)
	if err != nil {
		return err
	}
	form := url.Values{"target_path": {dir}, "path": {remote}, "size": {strconv.FormatInt(size, 10)}, "isdir": {"0"}, "autoinit": {"1"}, "rtype": {"0"}, "block_list": {string(raw)}}
	var init struct {
		Type    int      `json:"return_type"`
		ID      string   `json:"uploadid"`
		Missing []int    `json:"block_list"`
		Info    metadata `json:"info"`
	}
	if err = c.call(ctx, panAPI+"precreate", nil, form, &init); err != nil {
		return err
	}
	if init.Type == 2 {
		return checkCreated(init.Info, remote, size)
	}
	if init.Type != 1 || init.ID == "" {
		return ErrResponse
	}
	// Some Web responses supply only an upload ID, not a sparse index
	// list. In that case send every part exactly once, in order.
	if init.Missing == nil {
		init.Missing = make([]int, len(sums))
		for i := range init.Missing {
			init.Missing[i] = i
		}
	}
	var sent int64
	seen := make(map[int]bool)
	for _, i := range init.Missing {
		if i < 0 || i >= len(sums) || seen[i] {
			return ErrResponse
		}
		seen[i] = true
	}
	for _, i := range init.Missing {
		offset := int64(i) * n
		block := io.NewSectionReader(f, offset, min(n, size-offset))
		if err = c.sendBlock(ctx, remote, init.ID, i, offset, sent, block, sums[i], report); err != nil {
			return err
		}
		sent += block.Size()
	}
	final, err := f.Stat()
	if err != nil {
		return err
	}
	if final.Size() != size || !final.ModTime().Equal(st.ModTime()) {
		return errors.New("上传期间本地文件有变动，停止合并")
	}
	form.Del("autoinit")
	form.Set("uploadid", init.ID)
	var created metadata
	if err = c.call(ctx, panAPI+"create", nil, form, &created); err != nil {
		return err
	}
	return checkCreated(created, remote, size)
}
func checkCreated(m metadata, remote string, size int64) error {
	id, err := m.ID.Int64()
	if err != nil || id <= 0 || m.Path != remote || m.Size == nil || *m.Size != size || m.IsDir == nil || *m.IsDir != 0 {
		return ErrResponse
	}
	return nil
}
