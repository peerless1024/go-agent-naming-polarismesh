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
	"encoding/json"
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

func TestRelayRecordsOnlyAcceptedRunBatches(t *testing.T) {
	var calls atomic.Int32
	var accept atomic.Bool
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPut || r.URL.EscapedPath() != "/base%2Fprefix"+groupPath+"mcp" ||
			r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected forwarded request %s %s", r.Method, r.URL.EscapedPath())
		}
		if !accept.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set(receiptHeader, r.Header.Get(batchHeader))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer gateway.Close()

	run := t.TempDir()
	relay, err := newRelay(gateway.URL+"/base%2Fprefix", "test-token", run, "integration", "agent", "mcp")
	require.NoError(t, err)
	send := func(id, minute, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, groupPath+"mcp", strings.NewReader(body))
		req.Header.Set(versionHeader, "2")
		req.Header.Set(contextHeader, "sdk-test")
		req.Header.Set(batchHeader, id)
		req.Header.Set(minuteHeader, minute)
		req.Header.Set("Content-Type", "text/plain; version=0.0.4")
		res := httptest.NewRecorder()
		relay.ServeHTTP(res, req)
		return res
	}

	marker := filepath.Join(run, "push-mcp.accepted.json")
	require.Equal(t, http.StatusServiceUnavailable, send("first", "60", "first body").Code)
	_, err = os.Stat(marker)
	require.ErrorIs(t, err, os.ErrNotExist)

	accept.Store(true)
	require.Equal(t, http.StatusAccepted, send("first", "60", "first body").Code)
	require.Equal(t, http.StatusAccepted, send("first", "60", "first body").Code)
	require.Equal(t, http.StatusAccepted, send("second", "120", "second body").Code)

	data, err := os.ReadFile(marker)
	require.NoError(t, err)
	var accepted acceptedBatch
	require.NoError(t, json.Unmarshal(data, &accepted))
	require.Equal(t, acceptedBatch{
		SDKContextID: "sdk-test", BatchID: "second", Minute: 120, InstanceType: "mcp",
		GatewayStatus: http.StatusAccepted, GatewayReceipt: "second",
	}, accepted)
	entries, err := os.ReadDir(filepath.Join(run, "push-receipts"))
	require.NoError(t, err)
	require.Len(t, entries, 2)

	req := httptest.NewRequest(http.MethodDelete, groupPath+"mcp", http.NoBody)
	recorder := httptest.NewRecorder()
	relay.ServeHTTP(recorder, req)
	require.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
	require.Equal(t, int32(4), calls.Load())
}

func TestRelayRejectsMismatchedGatewayReceipt(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(receiptHeader, "another-batch")
		w.WriteHeader(http.StatusAccepted)
	}))
	defer gateway.Close()

	run := t.TempDir()
	relay, err := newRelay(gateway.URL, "", run, "integration", "agent", "mcp")
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPut, groupPath+"mcp", strings.NewReader("body"))
	req.Header.Set(versionHeader, "2")
	req.Header.Set(contextHeader, "sdk-test")
	req.Header.Set(batchHeader, "batch-1")
	req.Header.Set(minuteHeader, "60")
	response := httptest.NewRecorder()
	relay.ServeHTTP(response, req)
	require.Equal(t, http.StatusBadGateway, response.Code)
	_, err = os.Stat(filepath.Join(run, "push-mcp.accepted.json"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestRelayRejectsMissingGatewayReceipt(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer gateway.Close()

	run := t.TempDir()
	relay, err := newRelay(gateway.URL, "", run, "integration", "agent", "mcp")
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPut, groupPath+"mcp", strings.NewReader("body"))
	req.Header.Set(versionHeader, "2")
	req.Header.Set(contextHeader, "sdk-test")
	req.Header.Set(batchHeader, "batch-1")
	req.Header.Set(minuteHeader, "60")
	response := httptest.NewRecorder()
	relay.ServeHTTP(response, req)
	require.Equal(t, http.StatusBadGateway, response.Code)
	_, err = os.Stat(filepath.Join(run, "push-mcp.accepted.json"))
	require.ErrorIs(t, err, os.ErrNotExist)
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
	batch := batchRecord{InstanceType: "mcp", BatchID: "test"}
	status, receipt, err := relay.forward(context.Background(), http.Header{}, batch, nil)
	require.Equal(t, http.StatusBadGateway, status)
	require.Empty(t, receipt)
	require.ErrorContains(t, err, "307")
}
