/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

func TestPoolReportsToolCallsAcrossHTTPTransports(t *testing.T) {
	for _, transport := range []Transport{TransportStreamableHTTP, TransportSSE} {
		t.Run(string(transport), func(t *testing.T) {
			cfg := testConfig()
			cfg.Transport, cfg.EndpointPath = transport, "/mcp/observe"
			cfg.Host, cfg.Port = "", 0
			cfg.Timeout = 2 * time.Second
			legacy := transport == TransportSSE
			if legacy {
				cfg.ProtocolVersion = trpcmcp.ProtocolVersion_2024_11_05
			}
			cfg.ClientOptions = []trpcmcp.ClientOption{trpcmcp.WithRetry(trpcmcp.RetryConfig{
				MaxRetries: 1, InitialBackoff: time.Millisecond, BackoffFactor: 1, MaxBackoff: time.Millisecond,
			})}
			server := newToolMonitoringServer(t, cfg, legacy)
			address, err := url.Parse(server.URL)
			require.NoError(t, err)
			port, err := strconv.ParseUint(address.Port(), 10, 32)
			require.NoError(t, err)
			instance := testutil.InstanceWithProtocolMetadata("observed", address.Hostname(), string(transport), uint32(port), true, false,
				map[string]string{
					model.MCPMetadataKeyServerName:      cfg.Service,
					model.MCPMetadataKeyProtocolVersion: cfg.ProtocolVersion,
					model.MCPMetadataKeyEndpointPath:    cfg.EndpointPath,
				})
			reporter := &callResultReporter{}
			var calls []ToolCallCompletion
			pool, err := NewPool(PoolConfig{
				Config:   cfg,
				Consumer: &testutil.FakeInstanceLister{Responses: []*model.InstancesResponse{testutil.InstancesResponse(instance)}},
				Reporter: reporter,
				OnCallCompletion: func(_ context.Context, call ToolCallCompletion) {
					calls = append(calls, call)
				},
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, pool.Close()) })
			_, err = pool.Refresh(context.Background())
			require.NoError(t, err)
			require.Empty(t, calls)
			require.Nil(t, reporter.report)

			okStatus := http.StatusOK
			if legacy {
				okStatus = http.StatusAccepted
			}
			for i, tc := range []struct {
				tool       string
				httpStatus int
				status     model.RetStatus
				code       int32
				callError  bool
			}{
				{"search", okStatus, model.RetSuccess, 0, false},
				{"tool-error", okStatus, model.RetFail, -1, false},
				{"forbidden", http.StatusForbidden, model.RetFail, http.StatusForbidden, true},
				{"unavailable", http.StatusServiceUnavailable, model.RetFail, http.StatusServiceUnavailable, true},
				{"recover", okStatus, model.RetSuccess, 0, false},
				{"lost-after-retry", 0, model.RetFail, -1, true},
			} {
				start := time.Now()
				req := &trpcmcp.CallToolRequest{Params: trpcmcp.CallToolParams{Name: tc.tool}}
				result, err := pool.CallTool(context.Background(), req)
				if tc.callError {
					require.Error(t, err, tc.tool)
				} else {
					require.NoError(t, err, tc.tool)
					require.Equal(t, tc.tool == "tool-error", result.IsError)
				}
				require.Len(t, calls, i+1)
				call := calls[i]
				require.Same(t, instance, call.Instance)
				require.Equal(t, cfg.EndpointPath, call.EndpointPath)
				require.Equal(t, tc.tool, call.ToolName)
				require.Equal(t, tc.httpStatus, call.HTTPStatus, tc.tool)
				require.Equal(t, tc.status, call.RetStatus)
				require.False(t, call.CompletedAt.Before(start))
				require.Positive(t, call.Duration)
				require.Same(t, instance, reporter.report.CalledInstance)
				require.Equal(t, trpcmcp.MethodToolsCall, reporter.report.Method)
				require.Equal(t, model.InstanceTypeMCP, reporter.report.InstanceType)
				require.Equal(t, tc.status, reporter.report.RetStatus)
				require.Equal(t, tc.code, *reporter.report.RetCode)
				require.Equal(t, call.CompletedAt, reporter.report.Timestamp.Add(*reporter.report.Delay))
			}
		})
	}
}

func newToolMonitoringServer(t *testing.T, cfg Config, legacy bool) *httptest.Server {
	t.Helper()
	responses := make(chan []byte, 4)
	var mu sync.Mutex
	attempts := make(map[string]int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if legacy && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "event: endpoint\ndata: /messages\n\n")
			w.(http.Flusher).Flush()
			for {
				select {
				case <-r.Context().Done():
					return
				case response := <-responses:
					_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", response)
					w.(http.Flusher).Flush()
				}
			}
		}
		var request struct {
			ID     json.RawMessage        `json:"id"`
			Method string                 `json:"method"`
			Params trpcmcp.CallToolParams `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(request.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch request.Method {
		case trpcmcp.MethodInitialize:
			result = trpcmcp.InitializeResult{ProtocolVersion: cfg.ProtocolVersion, ServerInfo: cfg.ClientInfo}
		case trpcmcp.MethodToolsCall:
			tool := request.Params.Name
			mu.Lock()
			attempts[tool]++
			attempt := attempts[tool]
			mu.Unlock()
			switch {
			case tool == "forbidden":
				w.WriteHeader(http.StatusForbidden)
				return
			case tool == "unavailable", (tool == "recover" || tool == "lost-after-retry") && attempt == 1:
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			case tool == "lost-after-retry":
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close()
				return
			}
			result = map[string]any{"isError": tool == "tool-error", "content": []any{}}
		default:
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		response := map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}
		if legacy {
			body, err := json.Marshal(response)
			if err != nil {
				t.Error(err)
				return
			}
			responses <- body
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(server.Close)
	return server
}
