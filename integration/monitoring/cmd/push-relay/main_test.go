/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRelayRecordsOnlyAcknowledgedRunBatches(t *testing.T) {
	var calls atomic.Int32
	var ack atomic.Bool
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPut || r.URL.EscapedPath() != "/base%2Fprefix"+groupPath+"mcp" ||
			r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected forwarded request %s %s", r.Method, r.URL.EscapedPath())
		}
		if ack.Load() {
			w.Header().Set(receiptHeader, r.Header.Get(batchHeader))
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer gateway.Close()

	run := t.TempDir()
	relay, err := newRelay(gateway.URL+"/base%2Fprefix", "test-token", run, "integration", "agent", "mcp")
	require.NoError(t, err)
	snapshot := filepath.Join(run, "push-mcp.metrics")
	batch := func(service string, duration float64) string {
		labels := fmt.Sprintf("{callee_namespace=\"integration\",callee_service=%q}", service)
		return fmt.Sprintf("# TYPE upstream_rq_total gauge\nupstream_rq_total%s 1\n"+
			"# TYPE upstream_rq_timeout gauge\nupstream_rq_timeout%s %v\n"+
			"# TYPE upstream_rq_min_timeout gauge\nupstream_rq_min_timeout%s %v\n"+
			"# TYPE upstream_rq_max_timeout gauge\nupstream_rq_max_timeout%s %v\n", labels, labels, duration, labels, duration, labels, duration)
	}
	send := func(path, id, minute, contents string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(contents))
		req.Header.Set(versionHeader, "2")
		req.Header.Set(contextHeader, "sdk-test")
		req.Header.Set(batchHeader, id)
		req.Header.Set(minuteHeader, minute)
		req.Header.Set("Content-Type", "text/plain; version=0.0.4")
		res := httptest.NewRecorder()
		relay.ServeHTTP(res, req)
		return res
	}
	path := groupPath + "mcp"
	require.Equal(t, http.StatusBadGateway, send(path, "first", "60", batch("mcp", 0.25)).Code)
	_, err = os.Stat(snapshot)
	require.ErrorIs(t, err, os.ErrNotExist)
	ack.Store(true)
	require.Equal(t, http.StatusBadRequest, send(path, "foreign", "60", batch("other-run", 0.25)).Code)
	require.Equal(t, int32(1), calls.Load())
	// The relay can adapt the previous SDK's URL while still requiring a v2 receipt upstream.
	require.Equal(t, "first", send(oldGroupPath+"mcp", "first", "60", batch("mcp", 0.25)).Header().Get(receiptHeader))
	require.Equal(t, http.StatusAccepted, send(path, "first", "60", batch("mcp", 0.25)).Code)
	require.Equal(t, http.StatusAccepted, send(path, "second", "120", batch("mcp", 1.5)).Code)
	got, err := os.ReadFile(snapshot)
	require.NoError(t, err)
	for name, want := range map[string]string{"total": "} 2\n", "timeout": "} 1.75\n", "min_timeout": "} 0.25\n", "max_timeout": "} 1.5\n"} {
		var found bool
		for _, line := range strings.Split(string(got), "\n") {
			if strings.HasPrefix(line, "upstream_rq_"+name+"{") {
				found = true
				require.True(t, strings.HasSuffix(line+"\n", want), "%s %s", name, line)
			}
		}
		require.True(t, found, "missing %s", name)
	}
	entries, err := os.ReadDir(filepath.Join(run, "push-receipts"))
	require.NoError(t, err)
	require.Len(t, entries, 2)
	req := httptest.NewRequest(http.MethodDelete, oldGroupPath+"mcp", http.NoBody)
	recorder := httptest.NewRecorder()
	relay.ServeHTTP(recorder, req)
	require.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
	require.Equal(t, int32(4), calls.Load())
}

func TestRelayDoesNotFollowGatewayRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/followed" {
			t.Error("forwarded redirect")
			_, _ = io.WriteString(w, "unexpected")
			return
		}
		http.Redirect(w, r, "/followed", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	relay, err := newRelay(server.URL, "", t.TempDir(), "integration", "agent", "mcp")
	require.NoError(t, err)
	batch := receipt{InstanceType: "mcp", BatchID: "test"}
	status, err := relay.forward(context.Background(), http.Header{}, batch, nil)
	require.Equal(t, http.StatusBadGateway, status)
	require.ErrorContains(t, err, "307")
}
