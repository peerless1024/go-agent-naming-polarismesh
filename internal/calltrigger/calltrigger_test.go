/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package calltrigger

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoopbackHost(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:18080", "localhost:18080", "[::1]:18080", "127.0.0.5:0"} {
		_, err := LoopbackHost(addr)
		require.NoError(t, err, addr)
	}
	for _, addr := range []string{"0.0.0.0:18080", "10.0.0.1:18080", "example.com:18080", "127.0.0.1", ""} {
		_, err := LoopbackHost(addr)
		require.Error(t, err, addr)
	}
}

func TestListenLoopback(t *testing.T) {
	listener, err := listenLoopback("127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, listener.Close())

	_, err = listenLoopback("0.0.0.0:0")
	require.Error(t, err)
}

func TestTriggerReplaysRounds(t *testing.T) {
	rounds := 0
	runner := NewRunner(func(context.Context) error {
		rounds++
		return nil
	})
	handler := NewHandler(context.Background(), runner)

	for round := 1; round <= 2; round++ {
		recorder := triggerCall(handler, http.MethodPost, "/trigger")
		require.Equal(t, http.StatusOK, recorder.Code)
		body := decodeResponse(t, recorder)
		require.Equal(t, "ok", body.Status)
		require.Equal(t, round, body.Round)
	}
	require.Equal(t, 2, rounds)

	recorder := triggerCall(handler, http.MethodGet, "/trigger")
	require.Equal(t, http.StatusMethodNotAllowed, recorder.Code)

	recorder = triggerCall(handler, http.MethodGet, "/healthz")
	require.Equal(t, http.StatusOK, recorder.Code)

	recorder = triggerCall(handler, http.MethodPost, "/healthz")
	require.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
}

func TestTriggerReportsRoundError(t *testing.T) {
	runner := NewRunner(func(context.Context) error {
		return errors.New("call failed")
	})
	handler := NewHandler(context.Background(), runner)

	recorder := triggerCall(handler, http.MethodPost, "/trigger")
	require.Equal(t, http.StatusInternalServerError, recorder.Code)
	body := decodeResponse(t, recorder)
	require.Equal(t, "error", body.Status)
	require.Equal(t, 1, body.Round)
	require.Contains(t, body.Error, "call failed")
}

func TestTriggerRejectsConcurrentRound(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	runner := NewRunner(func(context.Context) error {
		close(started)
		<-release
		return nil
	})
	handler := NewHandler(context.Background(), runner)

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		first <- triggerCall(handler, http.MethodPost, "/trigger")
	}()
	<-started

	second := triggerCall(handler, http.MethodPost, "/trigger")
	require.Equal(t, http.StatusConflict, second.Code)
	body := decodeResponse(t, second)
	require.Equal(t, "busy", body.Status)

	close(release)
	recorder := <-first
	require.Equal(t, http.StatusOK, recorder.Code)
}

func triggerCall(handler http.Handler, method, target string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(method, target, nil))
	return recorder
}

func decodeResponse(t *testing.T, recorder *httptest.ResponseRecorder) response {
	t.Helper()
	var body response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	return body
}
