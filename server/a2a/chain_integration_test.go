/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package a2a_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"trpc.group/trpc-go/trpc-a2a-go/v2/protocol"
	a2aprotocolserver "trpc.group/trpc-go/trpc-a2a-go/v2/server"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/agentchain"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil"
	namingtest "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil/naming"
	adapterserver "trpc.group/trpc-go/trpc-agent-naming-polarismesh/server/a2a"
)

func TestA2AServerPropagatesVerifiedChainToRunner(t *testing.T) {
	runtime, err := adapteragent.New(
		adapteragent.WithConfig(testutil.ProviderConfig()),
		adapteragent.WithMetadataRegistrar(namingtest.NewFakeMetadataRegistrar()),
	)
	require.NoError(t, err)
	require.NoError(t, runtime.Prepare(context.Background()))
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })

	chainRunner := &capturingChainRunner{chains: make(chan agentchain.Context, 1)}
	server := newTestServer(t, runtime, chainRunner, adapterserver.WithChainContext(
		adapterserver.ChainMiddlewareOptions{
			Require: true,
			Verify: func(request *http.Request) error {
				if request.Header.Get("Authorization") != "Bearer trusted" {
					return context.Canceled
				}
				return nil
			},
		},
	))
	card, err := runtime.AgentCard()
	require.NoError(t, err)
	chain := agentchain.Context{ID: "chain-1", HopCount: 2, MaxHops: 3}
	response := sendUnaryWithHeaders(t, server, card.PrimaryURL(), map[string]string{
		"Authorization":           "Bearer trusted",
		agentchain.HeaderChainID:  chain.ID,
		agentchain.HeaderHopCount: "2",
		agentchain.HeaderMaxHops:  "3",
	})
	require.NotNil(t, response.GetTask())
	require.Equal(t, chain, <-chainRunner.chains)
}

func sendUnaryWithHeaders(
	t *testing.T,
	server *a2aprotocolserver.A2AServer,
	endpoint string,
	headers map[string]string,
) protocol.SendMessageResponse {
	t.Helper()
	payload, err := json.Marshal(struct {
		JSONRPC string                     `json:"jsonrpc"`
		ID      string                     `json:"id"`
		Method  string                     `json:"method"`
		Params  protocol.SendMessageParams `json:"params"`
	}{"2.0", "request", "SendMessage", protocol.SendMessageParams{
		Message: protocol.NewMessage(protocol.MessageRoleUser,
			[]*protocol.Part{protocol.NewTextPart("hi")}),
	}})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("A2A-Version", "1.0")
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	server.Handler().ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code)
	var envelope struct {
		Result protocol.SendMessageResponse `json:"result"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	return envelope.Result
}

type capturingChainRunner struct {
	chains chan agentchain.Context
}

func (r *capturingChainRunner) Run(
	ctx context.Context,
	_ string,
	_ string,
	_ model.Message,
	_ ...agent.RunOption,
) (<-chan *event.Event, error) {
	chain, _ := agentchain.FromContext(ctx)
	r.chains <- chain
	events := make(chan *event.Event, 2)
	events <- event.NewResponseEvent("test-invocation", "test-agent", &model.Response{
		Object:  model.ObjectTypeChatCompletion,
		Done:    true,
		Choices: []model.Choice{{Message: model.NewAssistantMessage("ok")}},
	})
	events <- event.NewResponseEvent("test-invocation", "test-agent", &model.Response{
		Object: model.ObjectTypeRunnerCompletion,
		Done:   true,
	})
	close(events)
	return events, nil
}

func (r *capturingChainRunner) Close() error {
	return nil
}

var _ runner.Runner = (*capturingChainRunner)(nil)
