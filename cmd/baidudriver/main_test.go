package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type stub func(*http.Request) (*http.Response, error)

func (s stub) RoundTrip(r *http.Request) (*http.Response, error) { return s(r) }
func TestCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BAIDUDRIVER_COOKIE", "")
	t.Setenv("BAIDUDRIVER_PROXY", "")
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	const secret = "BDUSS=fake_test; STOKEN=fake_private"
	calls := 0
	http.DefaultTransport = stub(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/api/user/getinfo" || r.Header.Get("Cookie") == "" {
			t.Fatal("unexpected request")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"errno":0,"records":[{"uk":123}]}`))}, nil
	})
	var out bytes.Buffer
	do := func(args ...string) error { return run(t.Context(), args, strings.NewReader(secret), &out) }
	if err := do("login", "--stdin"); err != nil {
		t.Fatal(err)
	}
	if err := do("whoami"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "123") || strings.Contains(out.String(), "fake_") || calls != 2 {
		t.Fatal("output or call count")
	}
	if err := do("logout"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".baidudriver", "cookie")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("credential not removed")
	}
	if do("whoami") == nil || do("login", secret) == nil || calls != 2 {
		t.Fatal("unexpected auth")
	}
}
func TestRoutes(t *testing.T) {
	for _, raw := range []string{"direct", "http://localhost:8080", "https://localhost", "socks5h://localhost:1080"} {
		if _, err := route(raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := route("file://secret@host"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("invalid proxy")
	}
}
