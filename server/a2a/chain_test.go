/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package a2a

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/agentchain"
)

func TestChainMiddlewarePropagatesVerifiedChain(t *testing.T) {
	verified := false
	middleware := NewChainMiddleware(ChainMiddlewareOptions{
		Require: true,
		Verify: func(request *http.Request) error {
			verified = request.Header.Get("Authorization") == "Bearer trusted"
			if !verified {
				return errors.New("untrusted")
			}
			return nil
		},
	})
	var received agentchain.Context
	handler := middleware.Wrap(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		received, _ = agentchain.FromContext(request.Context())
		writer.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodPost, "/a2a", nil)
	request.Header.Set("Authorization", "Bearer trusted")
	for key, value := range agentchain.Headers(agentchain.Context{ID: "chain-1", HopCount: 1, MaxHops: 3}) {
		request.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	require.True(t, verified)
	require.Equal(t, http.StatusNoContent, recorder.Code)
	require.Equal(t, agentchain.Context{ID: "chain-1", HopCount: 1, MaxHops: 3}, received)
}

func TestChainMiddlewareRejectsUntrustedOrIncompleteRequests(t *testing.T) {
	tests := []struct {
		name    string
		options ChainMiddlewareOptions
		headers map[string]string
		status  int
	}{
		{
			name:    "untrusted caller",
			options: ChainMiddlewareOptions{Verify: func(*http.Request) error { return errors.New("denied") }},
			status:  http.StatusUnauthorized,
		},
		{
			name: "missing required chain",
			options: ChainMiddlewareOptions{
				Require: true,
				Verify:  func(*http.Request) error { return nil },
			},
			status: http.StatusBadRequest,
		},
		{
			name:    "partial chain",
			options: ChainMiddlewareOptions{Verify: func(*http.Request) error { return nil }},
			headers: map[string]string{agentchain.HeaderChainID: "chain-1"},
			status:  http.StatusBadRequest,
		},
		{
			name: "invalid hop budget",
			options: ChainMiddlewareOptions{
				Verify: func(*http.Request) error { return nil },
			},
			headers: map[string]string{
				agentchain.HeaderChainID:  "chain-1",
				agentchain.HeaderHopCount: "4",
				agentchain.HeaderMaxHops:  "3",
			},
			status: http.StatusBadRequest,
		},
		{
			name: "chain without verifier",
			headers: map[string]string{
				agentchain.HeaderChainID:  "chain-1",
				agentchain.HeaderHopCount: "0",
				agentchain.HeaderMaxHops:  "3",
			},
			status: http.StatusUnauthorized,
		},
		{
			name:    "required chain without verifier",
			options: ChainMiddlewareOptions{Require: true},
			status:  http.StatusInternalServerError,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			called := false
			handler := NewChainMiddleware(test.options).Wrap(http.HandlerFunc(
				func(http.ResponseWriter, *http.Request) { called = true },
			))
			request := httptest.NewRequest(http.MethodPost, "/a2a", nil)
			for key, value := range test.headers {
				request.Header.Set(key, value)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			require.Equal(t, test.status, recorder.Code)
			require.False(t, called)
		})
	}
}
