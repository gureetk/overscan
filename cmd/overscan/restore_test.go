// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/admin"
	"overscan.gureet.ca/internal/store"
)

// TestRestoreFromTheAdmin puts a backup back in a server that runs, which
// starts again with it.
func TestRestoreFromTheAdmin(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	hash, err := admin.HashPassword(ctx, "correct horse", admin.Params{Memory: 64, Time: 1, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, filepath.Join(dir, store.FileName), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetAdminPassword(ctx, "admin", hash, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	st.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := ln.Addr().String()
	ln.Close()
	path := configFile(t, fmt.Sprintf("listen: %q\ndata_dir: %q\n", address, dir))
	var stdout, stderr bytes.Buffer // read once the server has ended
	ended := make(chan int, 1)
	go func() { ended <- run(ctx, []string{"-config", path}, nil, &stdout, &stderr, noEnv) }()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	var csrf string
	do := func(method, path, body string, want int, into any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, "http://"+address+"/api/admin/v1/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d, %s", method, path, res.StatusCode, data)
		}
		if into != nil {
			if err := json.Unmarshal(data, into); err != nil {
				t.Fatal(err)
			}
		}
	}
	// signIn signs in once the server answers.
	signIn := func() {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			res, err := client.Get("http://" + address + "/healthz")
			if err == nil {
				res.Body.Close()
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the server does not answer")
			}
		}
		var session struct {
			Token string `json:"csrf_token"`
		}
		do("POST", "session", `{"username": "admin", "password": "correct horse"}`, http.StatusOK, &session)
		csrf = session.Token
	}

	signIn()
	var made struct{ File string }
	do("POST", "backups", "", http.StatusCreated, &made)
	do("PATCH", "settings", `{"radio_apart": true}`, http.StatusOK, nil)
	do("POST", "backups/"+made.File+"/restore", "", http.StatusAccepted, nil)
	client.CloseIdleConnections()

	// The session has ended, and the setting is as it was.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		res, err := client.Get("http://" + address + "/api/admin/v1/settings")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusUnauthorized {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the server did not start again")
		}
	}
	signIn()
	var set struct {
		RadioApart bool `json:"radio_apart"`
	}
	do("GET", "settings", "", http.StatusOK, &set)
	if set.RadioApart {
		t.Error("the setting made after the backup is still there")
	}
	client.CloseIdleConnections()
	cancel()
	select {
	case code := <-ended:
		if code != 0 {
			t.Errorf("exit code %d", code)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the server did not stop")
	}
	log := stderr.String()
	if n := strings.Count(log, "msg=starting"); n != 2 || !strings.Contains(log, "a backup took the database's place") || strings.Contains(log, "level=ERROR") {
		t.Errorf("started %d times: %s", n, log)
	}
}
