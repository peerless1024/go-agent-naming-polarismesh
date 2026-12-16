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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

const largeMonitoringPayloadSize = 2 << 20

func TestPoolToolLabelBoundsCardinality(t *testing.T) {
	pool := &Pool{toolLabels: make(map[string]struct{})}
	require.Equal(t, "search", pool.toolLabel("search"))
	require.Equal(t, invalidToolLabel, pool.toolLabel(""))
	require.Equal(t, invalidToolLabel, pool.toolLabel("bad\nname"))
	require.Equal(t, invalidToolLabel, pool.toolLabel(strings.Repeat("x", maxToolLabelLength+1)))
	for i := 0; i < maxDistinctToolLabels-1; i++ {
		require.Equal(t, "tool-"+strconv.Itoa(i), pool.toolLabel("tool-"+strconv.Itoa(i)))
	}
	require.Equal(t, overflowToolLabel, pool.toolLabel("one-more-tool"))
	require.Equal(t, "search", pool.toolLabel("search"), "known tools remain stable")
}

func TestPoolToolLabelEscapesReservedNames(t *testing.T) {
	pool := &Pool{}
	for _, reserved := range []string{invalidToolLabel, overflowToolLabel} {
		require.Equal(t, "\\"+reserved, pool.toolLabel(reserved))
		require.Equal(t, "\\\\"+reserved, pool.toolLabel("\\"+reserved))
	}
	require.Equal(t, "\\search", pool.toolLabel("\\search"))
}

type subsetInstance struct {
	model.Instance
	subset string
}

func (i *subsetInstance) GetLogicSet() string { return i.subset }

func TestPoolRefreshKeepsCallInstanceSnapshot(t *testing.T) {
	cfg := testConfig()
	cfg.Host, cfg.Port, cfg.Timeout = "", 0, 3*time.Second
	instance := mcpInstance()
	old := &subsetInstance{Instance: instance, subset: "old"}
	current := &subsetInstance{Instance: instance, subset: "new"}
	connector := &slowCallConnector{
		fakeConnector: &fakeConnector{},
		started:       make(chan struct{}),
		release:       make(chan struct{}),
	}
	reporter := &callResultReporter{calls: make(chan *api.ServiceCallResult, 2)}
	builds := 0
	pool, err := NewPool(PoolConfig{
		Config:   cfg,
		Reporter: reporter,
		Consumer: &listerSequence{responses: []*model.InstancesResponse{
			testutil.InstancesResponse(old), testutil.InstancesResponse(current),
		}},
		ClientFactory: func(context.Context, Config, string) (trpcmcp.Connector, error) {
			builds++
			return connector, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = pool.Refresh(ctx)
	require.NoError(t, err)

	request := &trpcmcp.CallToolRequest{Params: trpcmcp.CallToolParams{Name: "search"}}
	callDone := make(chan error, 1)
	go func() {
		_, err := pool.CallTool(ctx, request)
		callDone <- err
	}()
	select {
	case <-connector.started:
	case <-ctx.Done():
		t.Fatal("MCP call did not start")
	}
	event, err := pool.Refresh(ctx)
	require.NoError(t, err)
	require.Empty(t, event)
	require.Equal(t, 1, builds)

	close(connector.release)
	require.NoError(t, <-callDone)
	report := reporter.take(t)
	require.Same(t, old, report.CalledInstance)
	require.Equal(t, "old", report.CalledInstance.GetLogicSet())

	_, err = pool.CallTool(ctx, request)
	require.NoError(t, err)
	report = reporter.take(t)
	require.Same(t, current, report.CalledInstance)
	require.Equal(t, "new", report.CalledInstance.GetLogicSet())
}

func TestPoolCompletionDoesNotWaitForReporter(t *testing.T) {
	cfg := testConfig()
	cfg.Host, cfg.Port = "", 0
	release := make(chan struct{})
	reporter := &callResultReporter{
		calls: make(chan *api.ServiceCallResult, 1), release: release, err: errors.New("report rejected"),
	}
	var completion ToolCallCompletion
	pool, err := NewPool(PoolConfig{
		Config:   cfg,
		Consumer: &listerSequence{responses: []*model.InstancesResponse{testutil.InstancesResponse(mcpInstance())}},
		Reporter: reporter,
		OnCallCompletion: func(_ context.Context, call ToolCallCompletion) {
			completion = call
		},
		ClientFactory: func(context.Context, Config, string) (trpcmcp.Connector, error) {
			return &toolErrorConnector{fakeConnector: &fakeConnector{}}, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	defer close(release)
	_, err = pool.Refresh(context.Background())
	require.NoError(t, err)

	type outcome struct {
		result *trpcmcp.CallToolResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := pool.CallTool(context.Background(), &trpcmcp.CallToolRequest{
			Params: trpcmcp.CallToolParams{Name: overflowToolLabel},
		})
		done <- outcome{result, err}
	}()
	report := reporter.take(t)
	require.Equal(t, model.RetFail, report.RetStatus)
	require.Equal(t, "\\"+overflowToolLabel, report.ToolName)
	select {
	case call := <-done:
		require.NoError(t, call.err)
		require.True(t, call.result.IsError)
		require.Equal(t, overflowToolLabel, completion.ToolName)
		require.Equal(t, report.CompletedAt, completion.CompletedAt)
	case <-time.After(time.Second):
		t.Fatal("MCP result and callback waited for the Reporter")
	}
}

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
			server, redirectedGETs := newToolMonitoringServer(t, cfg, legacy)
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
			reporter := &callResultReporter{calls: make(chan *api.ServiceCallResult, 16)}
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
			require.Empty(t, reporter.calls)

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
				{"redirect-to-get", http.StatusFound, model.RetFail, -1, true},
				{"redirect-to-post", okStatus, model.RetSuccess, 0, false},
				{"recover", okStatus, model.RetSuccess, 0, false},
				{"lost-after-retry", 0, model.RetFail, -1, true},
			} {
				start := time.Now()
				req := &trpcmcp.CallToolRequest{Params: trpcmcp.CallToolParams{Name: tc.tool}}
				if tc.tool == "unavailable" || tc.tool == "forbidden" {
					req.Params.Arguments = map[string]any{"payload": strings.Repeat("x", largeMonitoringPayloadSize)}
				}
				result, err := pool.CallTool(context.Background(), req)
				if tc.callError {
					require.Error(t, err, tc.tool)
					if tc.tool == "redirect-to-get" {
						require.EqualValues(t, 1, redirectedGETs.Load(), "the client still follows the GET")
					}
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
				report := reporter.take(t)
				require.Same(t, instance, report.CalledInstance)
				require.Equal(t, trpcmcp.MethodToolsCall, report.Method)
				require.Equal(t, tc.tool, report.ToolName)
				require.Equal(t, tc.httpStatus, report.HTTPStatus)
				require.Equal(t, call.CompletedAt, report.CompletedAt)
				require.Equal(t, model.InstanceTypeMCP, report.InstanceType)
				require.Equal(t, tc.status, report.RetStatus)
				require.Equal(t, tc.code, *report.RetCode)
				require.Equal(t, call.CompletedAt, report.Timestamp.Add(*report.Delay))
			}
			require.NoError(t, pool.Close())
			require.Empty(t, reporter.calls)
		})
	}
}

func TestPoolReportsTaskToolCallStatus(t *testing.T) {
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
			// Task submissions must stay un-replayed even with retry configured.
			cfg.ClientOptions = []trpcmcp.ClientOption{
				trpcmcp.WithTasks(true),
				trpcmcp.WithRetry(trpcmcp.RetryConfig{
					MaxRetries: 1, InitialBackoff: time.Millisecond, BackoffFactor: 1, MaxBackoff: time.Millisecond,
				}),
			}
			server, counts := newTaskMonitoringServer(t, cfg, legacy)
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
			reporter := &callResultReporter{calls: make(chan *api.ServiceCallResult, 16)}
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
				{"task-ok", okStatus, model.RetSuccess, 0, false},
				{"task-forbidden", http.StatusForbidden, model.RetFail, http.StatusForbidden, true},
				{"task-unavailable", http.StatusServiceUnavailable, model.RetFail, http.StatusServiceUnavailable, true},
				{"task-redirect", http.StatusTemporaryRedirect, model.RetFail, -1, true},
				{"task-permanent-redirect", http.StatusPermanentRedirect, model.RetFail, -1, true},
				{"task-poll-failed", okStatus, model.RetFail, -1, true},
			} {
				req := &trpcmcp.CallToolRequest{Params: trpcmcp.CallToolParams{Name: tc.tool}}
				if tc.tool == "task-unavailable" || tc.tool == "task-forbidden" {
					req.Params.Arguments = map[string]any{"payload": strings.Repeat("x", largeMonitoringPayloadSize)}
				}
				_, err := pool.CallTool(context.Background(), req)
				if tc.callError {
					require.Error(t, err, tc.tool)
				} else {
					require.NoError(t, err, tc.tool)
				}
				require.Len(t, calls, i+1)
				call := calls[i]
				require.Equal(t, tc.tool, call.ToolName)
				require.Equal(t, tc.httpStatus, call.HTTPStatus, tc.tool)
				require.Equal(t, tc.status, call.RetStatus, tc.tool)
				report := reporter.take(t)
				require.Equal(t, tc.code, *report.RetCode, tc.tool)
				require.Equal(t, tc.tool, report.ToolName, tc.tool)
				require.Equal(t, tc.httpStatus, report.HTTPStatus, tc.tool)
				require.Equal(t, call.CompletedAt, report.CompletedAt, tc.tool)
				require.EqualValues(t, 1, counts.submitted(tc.tool), "%s must be submitted once", tc.tool)
			}
			require.Zero(t, counts.replayed(), "a task submission must never be replayed")
			require.NoError(t, pool.Close())
			require.Empty(t, reporter.calls)
		})
	}
}

type taskMonitoringCounts struct {
	mu          sync.Mutex
	submissions map[string]int
	replays     int
}

func (c *taskMonitoringCounts) submit(tool string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.submissions[tool]++
}

func (c *taskMonitoringCounts) submitted(tool string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.submissions[tool]
}

func (c *taskMonitoringCounts) replay() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.replays++
}

func (c *taskMonitoringCounts) replayed() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.replays
}

func newTaskMonitoringServer(t *testing.T, cfg Config, legacy bool) (*httptest.Server, *taskMonitoringCounts) {
	t.Helper()
	responses := make(chan []byte, 4)
	counts := &taskMonitoringCounts{submissions: make(map[string]int)}
	replayPath := cfg.EndpointPath + "/replay"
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
		if r.URL.Path == replayPath {
			// net/http only follows this redirect when the body is replayable.
			counts.replay()
			w.WriteHeader(http.StatusOK)
			return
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
			counts.submit(tool)
			switch tool {
			case "task-forbidden":
				assertFullMonitoringPayload(t, request.Params)
				w.WriteHeader(http.StatusForbidden)
				return
			case "task-unavailable":
				assertFullMonitoringPayload(t, request.Params)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			case "task-redirect":
				w.Header().Set("Location", replayPath)
				w.WriteHeader(http.StatusTemporaryRedirect)
				return
			case "task-permanent-redirect":
				w.Header().Set("Location", replayPath)
				w.WriteHeader(http.StatusPermanentRedirect)
				return
			case "task-poll-failed":
				result = map[string]any{
					"resultType": "task", "taskId": "task-1", "status": "working", "pollIntervalMs": 0,
				}
			default:
				result = map[string]any{"isError": false, "content": []any{}}
			}
		case "tasks/get":
			w.WriteHeader(http.StatusInternalServerError)
			return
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
	return server, counts
}

func newToolMonitoringServer(t *testing.T, cfg Config, legacy bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	responses := make(chan []byte, 4)
	redirectedGETs := new(atomic.Int32)
	var mu sync.Mutex
	attempts := make(map[string]int)
	getPath, postPath := cfg.EndpointPath+"/get", cfg.EndpointPath+"/post"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == getPath {
			if r.Method != http.MethodGet {
				t.Errorf("redirected method = %s, want GET", r.Method)
			} else {
				redirectedGETs.Add(1)
			}
			w.WriteHeader(http.StatusForbidden)
			return
		}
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
				assertFullMonitoringPayload(t, request.Params)
				w.WriteHeader(http.StatusForbidden)
				return
			case tool == "redirect-to-get":
				w.Header().Set("Location", getPath)
				w.WriteHeader(http.StatusFound)
				return
			case tool == "redirect-to-post" && r.URL.Path != postPath:
				w.Header().Set("Location", postPath)
				w.WriteHeader(http.StatusTemporaryRedirect)
				return
			case tool == "unavailable":
				assertFullMonitoringPayload(t, request.Params)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			case (tool == "recover" || tool == "lost-after-retry") && attempt == 1:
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
	return server, redirectedGETs
}

func assertFullMonitoringPayload(t *testing.T, params trpcmcp.CallToolParams) {
	t.Helper()
	payload, _ := params.Arguments["payload"].(string)
	if len(payload) != largeMonitoringPayloadSize {
		t.Errorf("received payload of %d bytes, want %d", len(payload), largeMonitoringPayloadSize)
	}
}
