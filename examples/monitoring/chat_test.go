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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarismodel "github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/model"
	adaptermcp "trpc.group/trpc-go/trpc-agent-naming-polarismesh/mcp"
)

type unavailableConsumer struct {
	api.ConsumerAPI
}

func (unavailableConsumer) GetInstances(*api.GetInstancesRequest) (*polarismodel.InstancesResponse, error) {
	return nil, errors.New("MCP service is unavailable")
}

type stubAnswerer struct {
	questions []string
	reply     string
	err       error
}

func (s *stubAnswerer) tryAsk(_ context.Context, question string) (string, error) {
	s.questions = append(s.questions, question)
	return s.reply, s.err
}

func TestChatHandlerAnswersQuestions(t *testing.T) {
	answerer := &stubAnswerer{reply: "Sunny, 26C; 19 + 23 = 42"}
	handler := newChatHandler(context.Background(), answerer)

	recorder := chatCall(handler, http.MethodPost, "/chat", "application/json",
		`{"message":"What is the weather in Shenzhen?","question":"ignored"}`)
	require.Equal(t, http.StatusOK, recorder.Code)
	var body chatResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, "ok", body.Status)
	require.Equal(t, answerer.reply, body.Reply)
	require.GreaterOrEqual(t, body.ElapsedMS, 0.0)

	recorder = chatCall(handler, http.MethodPost, "/chat", "application/json",
		`{"question":"What is 19 + 23?"}`)
	require.Equal(t, http.StatusOK, recorder.Code)

	recorder = chatCall(handler, http.MethodPost, "/chat", "text/plain", "plain text question")
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Equal(t, []string{
		"What is the weather in Shenzhen?",
		"What is 19 + 23?",
		"plain text question",
	}, answerer.questions)

	recorder = chatCall(handler, http.MethodGet, "/healthz", "", "")
	require.Equal(t, http.StatusOK, recorder.Code)
}

func TestDiscoverChatToolsHonorsStartupTimeout(t *testing.T) {
	config := adaptermcp.DefaultConfig()
	config.Timeout = time.Second
	started := time.Now()
	_, err := discoverChatTools(
		context.Background(), 50*time.Millisecond,
		new(adaptermcp.Pool), unavailableConsumer{}, config,
	)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(started), time.Second)
}

func TestChatHandlerRejectsInvalidRequests(t *testing.T) {
	answerer := &stubAnswerer{reply: "unused"}
	handler := newChatHandler(context.Background(), answerer)

	recorder := chatCall(handler, http.MethodGet, "/chat", "", "")
	require.Equal(t, http.StatusMethodNotAllowed, recorder.Code)

	recorder = chatCall(handler, http.MethodPost, "/chat", "application/json", `{`)
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	recorder = chatCall(handler, http.MethodPost, "/chat", "application/json", `{"message":"   "}`)
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	recorder = chatCall(handler, http.MethodPost, "/chat", "text/plain", "   ")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	recorder = chatCall(handler, http.MethodPost, "/healthz", "", "")
	require.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
	require.Empty(t, answerer.questions)
}

func TestChatHandlerReportsQuestionError(t *testing.T) {
	answerer := &stubAnswerer{err: errors.New("model failed")}
	handler := newChatHandler(context.Background(), answerer)

	recorder := chatCall(handler, http.MethodPost, "/chat", "application/json", `{"message":"hi"}`)
	require.Equal(t, http.StatusInternalServerError, recorder.Code)
	var body chatResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, "error", body.Status)
	require.Contains(t, body.Error, "model failed")
}

type blockingAnswerer struct {
	mu      sync.Mutex
	started chan struct{}
	release chan struct{}
	reply   string
}

func (s *blockingAnswerer) tryAsk(context.Context, string) (string, error) {
	if !s.mu.TryLock() {
		return "", errChatBusy
	}
	defer s.mu.Unlock()
	close(s.started)
	<-s.release
	return s.reply, nil
}

func TestChatHandlerRejectsConcurrentQuestion(t *testing.T) {
	answerer := &blockingAnswerer{
		started: make(chan struct{}),
		release: make(chan struct{}),
		reply:   "done",
	}
	handler := newChatHandler(context.Background(), answerer)

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		first <- chatCall(handler, http.MethodPost, "/chat", "application/json", `{"message":"first"}`)
	}()
	<-answerer.started

	second := chatCall(handler, http.MethodPost, "/chat", "application/json", `{"message":"second"}`)
	require.Equal(t, http.StatusConflict, second.Code)
	var body chatResponse
	require.NoError(t, json.Unmarshal(second.Body.Bytes(), &body))
	require.Equal(t, "busy", body.Status)

	close(answerer.release)
	recorder := <-first
	require.Equal(t, http.StatusOK, recorder.Code)
}

func chatCall(handler http.Handler, method, target, contentType, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestCollectReply(t *testing.T) {
	t.Run("final message", func(t *testing.T) {
		events := make(chan *event.Event, 1)
		events <- &event.Event{Response: &model.Response{
			Done: true,
			Choices: []model.Choice{{
				Message: model.Message{Content: "hello"},
			}},
		}}
		close(events)

		reply, err := collectReply(context.Background(), events)
		require.NoError(t, err)
		require.Equal(t, "hello", reply)
	})

	t.Run("stream deltas", func(t *testing.T) {
		events := make(chan *event.Event, 3)
		events <- &event.Event{Response: &model.Response{
			IsPartial: true,
			Choices:   []model.Choice{{Delta: model.Message{Content: "hel"}}},
		}}
		events <- &event.Event{Response: &model.Response{
			IsPartial: true,
			Choices:   []model.Choice{{Delta: model.Message{Content: "lo"}}},
		}}
		events <- &event.Event{Response: &model.Response{
			Done:    true,
			Choices: []model.Choice{{Message: model.Message{Content: "hello"}}},
		}}
		close(events)

		reply, err := collectReply(context.Background(), events)
		require.NoError(t, err)
		require.Equal(t, "hello", reply)
	})

	t.Run("agent error", func(t *testing.T) {
		events := make(chan *event.Event, 1)
		events <- &event.Event{Response: &model.Response{
			Error: &model.ResponseError{Message: "model failed"},
		}}
		close(events)

		_, err := collectReply(context.Background(), events)
		require.ErrorContains(t, err, "model failed")
	})

	t.Run("skips tool response choices", func(t *testing.T) {
		events := make(chan *event.Event, 1)
		events <- &event.Event{Response: &model.Response{
			Done: true,
			Choices: []model.Choice{
				{Message: model.Message{Role: model.RoleAssistant, Content: "answer"}},
				{Message: model.Message{Role: model.RoleTool, Content: "tool output", ToolID: "call_1"}},
			},
		}}
		close(events)

		reply, err := collectReply(context.Background(), events)
		require.NoError(t, err)
		require.Equal(t, "answer", reply)
	})

	t.Run("empty stream", func(t *testing.T) {
		events := make(chan *event.Event)
		close(events)

		_, err := collectReply(context.Background(), events)
		require.ErrorContains(t, err, "no text")
	})
}
