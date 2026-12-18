/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	modelpb "github.com/polarismesh/polaris-go/pkg/model/pb"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/wrapperspb"
	a2aclient "trpc.group/trpc-go/trpc-a2a-go/v2/client"
	"trpc.group/trpc-go/trpc-a2a-go/v2/protocol"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentcard"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/agentchain"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil"
	agentcardtest "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil/agentcard"
	adapternaming "trpc.group/trpc-go/trpc-agent-naming-polarismesh/naming"
)

type recordingInstanceLister struct {
	mu       sync.Mutex
	requests []*api.GetInstancesRequest
	response *model.InstancesResponse
	err      error
}

type contextualInstanceLister struct {
	*recordingInstanceLister
	tokens []string
}

func (l *contextualInstanceLister) GetInstancesWithContext(
	ctx context.Context, request *api.GetInstancesRequest,
) (*model.InstancesResponse, error) {
	token, _ := CatalogTokenFromContext(ctx)
	l.tokens = append(l.tokens, token)
	return l.GetInstances(request)
}

type a2aTestTransport func(*http.Request) (*http.Response, error)

func (f a2aTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func a2aTestResponse(code int, body string) *http.Response {
	return &http.Response{
		StatusCode:    code,
		Header:        http.Header{"Content-Type": {"application/json"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: -1,
	}
}

const a2aTestReply = `{"jsonrpc":"2.0","id":"test","result":{"message":{"messageId":"test","role":"ROLE_AGENT","parts":[{"text":"remote reply"}]}}}`

func newA2ATestLister(t *testing.T) *recordingInstanceLister {
	t.Helper()
	return &recordingInstanceLister{
		response: testutil.InstancesResponse(testutil.InstanceWithMetadata(
			"instance", "127.0.0.1", 18080, true, false, agentcardtest.CardMetadata(t, "127.0.0.1", 18080))),
	}
}

func (l *recordingInstanceLister) GetInstances(
	request *api.GetInstancesRequest,
) (*model.InstancesResponse, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.requests = append(l.requests, request)
	return l.response, l.err
}

func TestNewAgentInvocationResult(t *testing.T) {
	message := protocol.NewMessage(protocol.MessageRoleAgent, []*protocol.Part{
		protocol.NewTextPart("hello"),
		protocol.NewDataPart(map[string]any{"ignored": true}),
		protocol.NewTextPart("hello"),
		protocol.NewTextPart("world"),
	})
	result, err := newAgentInvocationResult(protocol.NewSendMessageResponseMessage(&message))
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, result.Status)
	require.Equal(t, "hello\nworld", result.Text)

	completed := &protocol.Task{
		ID: "task-1",
		Status: protocol.TaskStatus{
			State:   protocol.TaskStateCompleted,
			Message: protocol.NewAgentText("status"),
		},
		Artifacts: []protocol.Artifact{{
			ArtifactID: "artifact-1",
			Parts: []*protocol.Part{
				protocol.NewTextPart("status"),
				protocol.NewTextPart("artifact"),
			},
		}},
	}
	result, err = newAgentInvocationResult(protocol.NewSendMessageResponseTask(completed))
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, result.Status)
	require.Equal(t, "task-1", result.TaskID)
	require.Equal(t, "status\nartifact", result.Text)

	for state, expected := range map[protocol.TaskState]string{
		protocol.TaskStateInputRequired: InvocationStatusInputRequired,
		protocol.TaskStateAuthRequired:  InvocationStatusAuthRequired,
		protocol.TaskStateFailed:        InvocationStatusFailed,
		protocol.TaskStateRejected:      InvocationStatusFailed,
		protocol.TaskStateCanceled:      InvocationStatusFailed,
		protocol.TaskStateSubmitted:     InvocationStatusPending,
		protocol.TaskStateWorking:       InvocationStatusPending,
	} {
		task := &protocol.Task{
			ID: "task-2",
			Status: protocol.TaskStatus{
				State:   state,
				Message: protocol.NewAgentText(string(state)),
			},
		}
		result, err = newAgentInvocationResult(protocol.NewSendMessageResponseTask(task))
		require.NoError(t, err)
		require.Equal(t, expected, result.Status)
		require.Equal(t, string(state), result.Text)
	}

	_, err = newAgentInvocationResult(nil)
	require.Error(t, err)
	_, err = newAgentInvocationResult(&protocol.SendMessageResponse{})
	require.Error(t, err)
	_, err = newAgentInvocationResult(protocol.NewSendMessageResponseTask(&protocol.Task{}))
	require.Error(t, err)
}

func TestPolarisAgentInvokerQueriesOnlySelectedCandidate(t *testing.T) {
	type capturedRequest struct {
		headers http.Header
		params  protocol.SendMessageParams
	}
	captured := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var envelope struct {
			ID     json.RawMessage            `json:"id"`
			Params protocol.SendMessageParams `json:"params"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			http.Error(writer, "invalid request", http.StatusBadRequest)
			return
		}
		captured <- capturedRequest{headers: request.Header.Clone(), params: envelope.Params}
		message := protocol.NewMessage(protocol.MessageRoleAgent,
			[]*protocol.Part{protocol.NewTextPart("remote result")})
		payload, err := json.Marshal(struct {
			JSONRPC string                        `json:"jsonrpc"`
			ID      json.RawMessage               `json:"id"`
			Result  *protocol.SendMessageResponse `json:"result"`
		}{"2.0", envelope.ID, protocol.NewSendMessageResponseMessage(&message)})
		if err != nil {
			http.Error(writer, "invalid response", http.StatusInternalServerError)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write(payload)
	}))
	defer server.Close()
	host, port := serverHostPort(t, server.URL)
	instance := testutil.InstanceWithMetadata(
		"instance", host, uint32(port), true, false,
		agentcardtest.CardMetadata(t, host, port))
	lister := &recordingInstanceLister{response: testutil.InstancesResponse(instance)}
	runtime := newInvokerRuntime(t, lister)
	candidate := AgentCandidate{Namespace: "Production", Service: "customer-agent", Source: "catalog"}
	clientFactoryCalls := 0
	requestFactoryCalls := 0
	invoker := &polarisAgentInvoker{
		runtime: runtime,
		clientOptions: func(_ context.Context, actual AgentCandidate) ([]a2aclient.Option, error) {
			clientFactoryCalls++
			require.Equal(t, candidate.Service, actual.Service)
			return []a2aclient.Option{
				a2aclient.WithHTTPClient(server.Client()),
				a2aclient.WithTimeout(time.Second),
				a2aclient.WithProtocolBinding(protocol.ProtocolBindingHTTPJSON),
				a2aclient.WithTenant("spoofed-tenant"),
				nil,
			}, nil
		},
		requestOptions: func(_ context.Context, actual AgentCandidate) ([]a2aclient.RequestOption, error) {
			requestFactoryCalls++
			require.Equal(t, candidate.Service, actual.Service)
			return []a2aclient.RequestOption{
				a2aclient.WithRequestHeader("X-Custom", "custom"),
				a2aclient.WithRequestHeaders(map[string]string{
					agentchain.HeaderChainID:                   "spoofed",
					agentchain.HeaderMaxHops:                   "5",
					strings.ToLower(agentchain.HeaderMaxHops):  "5",
					strings.ToLower(agentchain.HeaderHopCount): "0",
				}),
				nil,
			}, nil
		},
	}
	chain := agentchain.Context{ID: "chain-1", HopCount: 1, MaxHops: 3}

	result, err := invoker.Invoke(context.Background(), AgentInvocationRequest{
		Candidate: candidate,
		Task:      "refund order 123",
		CallerKey: "caller-1",
		Chain:     chain,
	})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, result.Status)
	require.Equal(t, "remote result", result.Text)
	require.Equal(t, 1, clientFactoryCalls)
	require.Equal(t, 1, requestFactoryCalls)
	require.Len(t, lister.requests, 1)
	require.Equal(t, "Production", lister.requests[0].Namespace)
	require.Equal(t, "customer-agent", lister.requests[0].Service)

	request := <-captured
	require.Equal(t, chain.ID, request.headers.Get(agentchain.HeaderChainID))
	require.Equal(t, "1", request.headers.Get(agentchain.HeaderHopCount))
	require.Equal(t, "3", request.headers.Get(agentchain.HeaderMaxHops))
	require.Equal(t, "custom", request.headers.Get("X-Custom"))
	require.Len(t, request.params.Message.Parts, 1)
	require.Equal(t, "refund order 123", request.params.Message.Parts[0].TextContent())
	require.Empty(t, request.params.Tenant)
}

func TestPolarisAgentInvokerBoundsRemoteCall(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		select {
		case <-request.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	host, port := serverHostPort(t, server.URL)
	instance := testutil.InstanceWithMetadata(
		"instance", host, uint32(port), true, false,
		agentcardtest.CardMetadata(t, host, port))
	lister := &recordingInstanceLister{response: testutil.InstancesResponse(instance)}
	config := adapterconfig.DefaultConfig()
	config.Namespace = "Production"
	config.ServiceName = "coordinator"
	config.AgentName = "coordinator"
	config.PolarisRequestTimeout = 20 * time.Millisecond
	runtime, err := New(WithConfig(config), WithConsumerAPI(lister))
	require.NoError(t, err)
	require.NoError(t, runtime.Prepare(context.Background()))
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })
	invoker := &polarisAgentInvoker{
		runtime: runtime,
		clientOptions: func(context.Context, AgentCandidate) ([]a2aclient.Option, error) {
			return []a2aclient.Option{a2aclient.WithHTTPClient(server.Client())}, nil
		},
	}

	_, err = invoker.Invoke(context.Background(), AgentInvocationRequest{
		Candidate: AgentCandidate{Namespace: "Production", Service: "customer-agent", Source: "catalog"},
		Task:      "task",
		CallerKey: "caller",
		Chain:     agentchain.Context{ID: "chain-1", HopCount: 0, MaxHops: 3},
	})
	close(release)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestPolarisAgentInvokerRequiresContextAwareListerForPerCallCredentials(t *testing.T) {
	lister := &recordingInstanceLister{response: testutil.InstancesResponse()}
	runtime := newInvokerRuntime(t, lister)
	invoker := &polarisAgentInvoker{runtime: runtime}

	_, err := invoker.Invoke(WithCatalogToken(context.Background(), "caller-token"), AgentInvocationRequest{
		Candidate: AgentCandidate{Namespace: "Production", Service: "customer-agent"},
		Task:      "task",
		CallerKey: "caller",
		Chain:     agentchain.Context{ID: "chain-1", HopCount: 0, MaxHops: 3},
	})
	require.ErrorContains(t, err, "context-aware instance lister")
	require.Empty(t, lister.requests)
}

func TestAutoDiscoveryPassesSameCallerCredentialToCatalogAndInstances(t *testing.T) {
	lister := &contextualInstanceLister{recordingInstanceLister: newA2ATestLister(t)}
	rt := newInvokerRuntime(t, lister)
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("customer-agent"))}
	discovery, err := rt.NewAutoDiscovery(
		WithAutoDiscoveryCatalog(catalog),
		WithA2AClientOptions(func(context.Context, AgentCandidate) ([]a2aclient.Option, error) {
			client := &http.Client{Transport: a2aTestTransport(func(req *http.Request) (*http.Response, error) {
				_ = req.Body.Close()
				return a2aTestResponse(http.StatusOK, a2aTestReply), nil
			})}
			return []a2aclient.Option{a2aclient.WithHTTPClient(client)}, nil
		}),
	)
	require.NoError(t, err)
	ctx := WithCatalogToken(newAutoInvocationContext(), "caller-token")
	search, err := discovery.discover(ctx, discoverAgentsInput{Query: "customer"})
	require.NoError(t, err)
	require.Len(t, search.Candidates, 1)
	output, err := discovery.invoke(ctx, invokeAgentInput{CandidateID: search.Candidates[0].CandidateID, Task: "test"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, output.Status)
	require.Equal(t, []string{"caller-token"}, lister.tokens)
	require.Len(t, catalog.contexts, 2)
	for _, catalogCtx := range catalog.contexts {
		token, _ := CatalogTokenFromContext(catalogCtx)
		require.Equal(t, "caller-token", token)
	}
}

func TestPolarisAgentInvokerRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("Content-Length", "2048")
		_, _ = writer.Write(make([]byte, 2048))
	}))
	defer server.Close()
	host, port := serverHostPort(t, server.URL)
	instance := testutil.InstanceWithMetadata(
		"instance", host, uint32(port), true, false,
		agentcardtest.CardMetadata(t, host, port))
	lister := &recordingInstanceLister{response: testutil.InstancesResponse(instance)}
	runtime := newInvokerRuntime(t, lister)
	invoker := &polarisAgentInvoker{
		runtime:          runtime,
		maxResponseBytes: 1024,
		clientOptions: func(context.Context, AgentCandidate) ([]a2aclient.Option, error) {
			return []a2aclient.Option{a2aclient.WithHTTPClient(server.Client())}, nil
		},
	}

	_, err := invoker.Invoke(context.Background(), AgentInvocationRequest{
		Candidate: AgentCandidate{Namespace: "Production", Service: "customer-agent", Source: "catalog"},
		Task:      "task",
		CallerKey: "caller",
		Chain:     agentchain.Context{ID: "chain-1", HopCount: 0, MaxHops: 3},
	})
	require.ErrorIs(t, err, errA2AResponseTooLarge)
}

func TestAutoDiscoveryBlocksSupersededSendAfterOptions(t *testing.T) {
	for _, phase := range []string{"client", "request"} {
		t.Run(phase, func(t *testing.T) {
			rt := newInvokerRuntime(t, newA2ATestLister(t))
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(release) })
			sent := make(chan struct{}, 1)
			client := &http.Client{Transport: a2aTestTransport(func(*http.Request) (*http.Response, error) {
				sent <- struct{}{}
				return a2aTestResponse(http.StatusOK, a2aTestReply), nil
			})}
			discovery, err := rt.NewAutoDiscovery(
				WithAutoDiscoveryCatalog(&fakeAgentCatalog{response: catalogResponse(
					catalogService("customer-agent"), catalogService("order-agent"),
				)}),
				WithA2AClientOptions(func(ctx context.Context, _ AgentCandidate) ([]a2aclient.Option, error) {
					if phase == "client" {
						close(entered)
						select {
						case <-release:
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}
					return []a2aclient.Option{a2aclient.WithHTTPClient(client)}, nil
				}),
				WithA2ARequestOptions(func(ctx context.Context, _ AgentCandidate) ([]a2aclient.RequestOption, error) {
					if phase == "request" {
						close(entered)
						select {
						case <-release:
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}
					return nil, nil
				}),
			)
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(newAutoInvocationContext(), 3*time.Second)
			defer cancel()
			search, err := discovery.discover(ctx, discoverAgentsInput{Query: "customer"})
			require.NoError(t, err)
			require.Len(t, search.Candidates, 1)
			type invocation struct {
				output invokeAgentOutput
				err    error
			}
			done := make(chan invocation, 1)
			go func() {
				output, err := discovery.invoke(ctx, invokeAgentInput{CandidateID: search.Candidates[0].CandidateID, Task: "test"})
				done <- invocation{output, err}
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("invocation did not reach options factory")
			}
			_, err = discovery.discover(ctx, discoverAgentsInput{Query: "order"})
			require.NoError(t, err)
			once.Do(func() { close(release) })
			select {
			case result := <-done:
				require.NoError(t, result.err)
				require.Equal(t, InvocationStatusCandidateExpired, result.output.Status)
			case <-ctx.Done():
				t.Fatal("superseded invocation did not return")
			}
			require.Empty(t, sent)
		})
	}
}

func TestPolarisAgentInvokerVerifiesActualInstanceOrigin(t *testing.T) {
	for _, origin := range []model.ServiceKey{
		{Namespace: "Shared", Service: "customer-agent"},
		{Namespace: "Production", Service: "alias-target"},
		{Namespace: "", Service: ""},
	} {
		t.Run(origin.Namespace+"/"+origin.Service, func(t *testing.T) {
			lister := newA2ATestLister(t)
			instance := lister.response.Instances[0].(*modelpb.InstanceInProto)
			instance.Namespace = wrapperspb.String(origin.Namespace)
			instance.Service = wrapperspb.String(origin.Service)
			require.Equal(t, "Production", instance.GetNamespace())
			require.Equal(t, "customer-agent", instance.GetService())
			invoker := &polarisAgentInvoker{
				runtime: newInvokerRuntime(t, lister),
				clientOptions: func(context.Context, AgentCandidate) ([]a2aclient.Option, error) {
					t.Error("A2A client created for an instance outside the selected service")
					return nil, errors.New("unexpected A2A client creation")
				},
			}
			result, err := invoker.Invoke(context.Background(), a2aTestInvocation())
			require.NoError(t, err)
			require.Equal(t, InvocationStatusCandidateUnavailable, result.Status)
		})
	}
}

func a2aTestInvocation() AgentInvocationRequest {
	return AgentInvocationRequest{
		Candidate: AgentCandidate{Namespace: "Production", Service: "customer-agent", Source: "catalog"},
		Task:      "test task",
		CallerKey: "test caller",
		Chain:     ChainContext{ID: "trusted-chain", HopCount: 1, MaxHops: 3},
	}
}

func TestPolarisAgentInvokerRejectsRedirects(t *testing.T) {
	for _, code := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		var sends int
		checkRedirect := func(*http.Request, []*http.Request) error {
			t.Error("shared client's redirect policy was called")
			return nil
		}
		client := &http.Client{CheckRedirect: checkRedirect, Transport: a2aTestTransport(func(req *http.Request) (*http.Response, error) {
			sends++
			_ = req.Body.Close()
			require.Equal(t, "127.0.0.1:18080", req.URL.Host)
			response := a2aTestResponse(code, "private downstream body")
			response.Header.Set("Location", "http://other.example/a2a")
			return response, nil
		})}
		invoker := &polarisAgentInvoker{
			runtime: newInvokerRuntime(t, newA2ATestLister(t)),
			clientOptions: func(context.Context, AgentCandidate) ([]a2aclient.Option, error) {
				return []a2aclient.Option{a2aclient.WithHTTPClient(client)}, nil
			},
		}
		_, err := invoker.Invoke(context.Background(), a2aTestInvocation())
		require.ErrorIs(t, err, a2aHTTPStatusError(code))
		require.NotContains(t, err.Error(), "private downstream body")
		require.Equal(t, 1, sends)
		require.NotNil(t, client.CheckRedirect)
	}
}

type incompleteA2ABody struct {
	closed bool
}

func (*incompleteA2ABody) Read(buffer []byte) (int, error) {
	return copy(buffer, a2aTestReply), io.ErrUnexpectedEOF
}

func (b *incompleteA2ABody) Close() error {
	b.closed = true
	return nil
}

func TestPolarisAgentInvokerReadsFullResponseBeforeDecoding(t *testing.T) {
	const padding = 512
	t.Run("exact limit", func(t *testing.T) {
		invokeWithA2ABody(t, a2aTestResponse(http.StatusOK, a2aTestReply+strings.Repeat(" ", padding)), nil)
	})
	t.Run("chunked over limit", func(t *testing.T) {
		invokeWithA2ABody(t, a2aTestResponse(http.StatusOK, a2aTestReply+strings.Repeat(" ", padding+2)), errA2AResponseTooLarge)
	})
	t.Run("read failure after valid JSON", func(t *testing.T) {
		body := &incompleteA2ABody{}
		response := a2aTestResponse(http.StatusOK, "")
		response.Body = body
		invokeWithA2ABody(t, response, io.ErrUnexpectedEOF)
		require.True(t, body.closed)
	})
}

func invokeWithA2ABody(t *testing.T, response *http.Response, expected error) {
	t.Helper()
	invoker := &polarisAgentInvoker{
		runtime:          newInvokerRuntime(t, newA2ATestLister(t)),
		maxResponseBytes: int64(len(a2aTestReply) + 512),
		clientOptions: func(context.Context, AgentCandidate) ([]a2aclient.Option, error) {
			return []a2aclient.Option{a2aclient.WithHTTPClient(&http.Client{Transport: a2aTestTransport(func(req *http.Request) (*http.Response, error) {
				_ = req.Body.Close()
				return response, nil
			})})}, nil
		},
	}
	result, err := invoker.Invoke(context.Background(), a2aTestInvocation())
	require.ErrorIs(t, err, expected)
	if expected == nil {
		require.Equal(t, "remote reply", result.Text)
	}
}

func TestPolarisAgentInvokerClassifiesCandidateResolution(t *testing.T) {
	tests := []struct {
		name     string
		lister   *recordingInstanceLister
		expected string
	}{
		{
			name: "unauthorized",
			lister: &recordingInstanceLister{
				err: model.NewSDKError(model.ErrCodeUnauthorized, nil, "denied"),
			},
			expected: InvocationStatusCandidateUnauthorized,
		},
		{
			name:     "no instance",
			lister:   &recordingInstanceLister{response: testutil.InstancesResponse()},
			expected: InvocationStatusCandidateUnavailable,
		},
		{
			name: "service not found",
			lister: &recordingInstanceLister{
				err: model.NewSDKError(model.ErrCodeServiceNotFound, nil, "missing"),
			},
			expected: InvocationStatusCandidateUnavailable,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime := newInvokerRuntime(t, test.lister)
			invoker := &polarisAgentInvoker{runtime: runtime}
			result, err := invoker.Invoke(context.Background(), AgentInvocationRequest{
				Candidate: AgentCandidate{Namespace: "Production", Service: "customer-agent"},
				Task:      "task",
				CallerKey: "caller",
				Chain:     agentchain.Context{ID: "chain-1", HopCount: 0, MaxHops: 3},
			})
			require.NoError(t, err)
			require.Equal(t, test.expected, result.Status)
		})
	}
}

func mixedV0Instance(t *testing.T, id string, port int) model.Instance {
	t.Helper()
	cfg := testutil.ProviderConfig()
	cfg.A2AVersion = "0.3"
	cfg.AdvertisePort = port
	cardJSON := `{"name":"customer-agent","description":"legacy","version":"1.2.3",` +
		`"url":"http://127.0.0.1:` + strconv.Itoa(port) + `/a2a",` +
		`"preferredTransport":"JSONRPC","protocolVersion":"0.2.5",` +
		`"capabilities":{"streaming":false},"defaultInputModes":["text/plain"],` +
		`"defaultOutputModes":["text/plain"],` +
		`"skills":[{"id":"answer","name":"answer","description":"answer","tags":["support"]}]}`
	metadata, err := agentcard.BuildAgentInstanceMetadataFromRaw(
		cfg, agentcard.SchemaVersionV03, []byte(cardJSON),
	)
	require.NoError(t, err)
	return testutil.InstanceWithMetadata(id, "127.0.0.1", uint32(port), true, false, metadata)
}

func TestPolarisAgentInvokerSelectsV1AmongMixedProtocolInstances(t *testing.T) {
	v1Instance := testutil.InstanceWithMetadata(
		"b-v1", "127.0.0.1", 18080, true, false,
		agentcardtest.CardMetadata(t, "127.0.0.1", 18080),
	)
	v0Instance := mixedV0Instance(t, "a-v0", 18081)
	lister := &recordingInstanceLister{
		response: testutil.InstancesResponse(v0Instance, v1Instance),
	}
	runtime := newInvokerRuntime(t, lister)
	var requestedPorts []string
	invoker := &polarisAgentInvoker{
		runtime: runtime,
		clientOptions: func(context.Context, AgentCandidate) ([]a2aclient.Option, error) {
			client := &http.Client{Transport: a2aTestTransport(func(req *http.Request) (*http.Response, error) {
				requestedPorts = append(requestedPorts, req.URL.Port())
				_ = req.Body.Close()
				return a2aTestResponse(http.StatusOK, a2aTestReply), nil
			})}
			return []a2aclient.Option{a2aclient.WithHTTPClient(client)}, nil
		},
	}
	result, err := invoker.Invoke(context.Background(), AgentInvocationRequest{
		Candidate: AgentCandidate{Namespace: "Production", Service: "customer-agent", Source: "catalog"},
		Task:      "mixed version",
		CallerKey: "caller",
		Chain:     agentchain.Context{ID: "chain-1", HopCount: 0, MaxHops: 3},
	})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, result.Status)
	require.NotEmpty(t, requestedPorts)
	for _, port := range requestedPorts {
		require.Equal(t, "18080", port)
	}
}

func newInvokerRuntime(t *testing.T, lister adapternaming.InstanceLister) *Runtime {
	t.Helper()
	config := adapterconfig.DefaultConfig()
	config.Namespace = "Production"
	config.ServiceName = "coordinator"
	config.AgentName = "coordinator"
	config.AutoDiscovery.Enabled = true
	runtime, err := New(WithConfig(config), WithConsumerAPI(lister))
	require.NoError(t, err)
	require.NoError(t, runtime.Prepare(context.Background()))
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })
	return runtime
}

func serverHostPort(t *testing.T, rawURL string) (string, int) {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	require.NoError(t, err)
	host, portValue, err := net.SplitHostPort(parsed.Host)
	require.NoError(t, err)
	port, err := strconv.Atoi(portValue)
	require.NoError(t, err)
	return host, port
}
