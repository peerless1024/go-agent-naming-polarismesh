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
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	polarisprom "github.com/polarismesh/polaris-go/plugin/metrics/prometheus"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/examples/internal/demo"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/examples/internal/polaristoolset"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/calltrigger"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/localip"
	adaptermcp "trpc.group/trpc-go/trpc-agent-naming-polarismesh/mcp"
	adapternaming "trpc.group/trpc-go/trpc-agent-naming-polarismesh/naming"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

const (
	chatAgentDescription = "An LLM Agent that answers questions with Polaris-discovered MCP tools"
	chatAgentInstruction = "You are a helpful assistant whose model and tool calls are monitored by Polaris. " +
		"Use the available MCP tools when they are relevant: get_weather answers weather questions, " +
		"and add calculates arithmetic."
)

// discoverChatTools bounds the complete initial MCP discovery, pool refresh,
// connection, and tool listing with the example's startup timeout.
func discoverChatTools(
	ctx context.Context,
	timeout time.Duration,
	pool *adaptermcp.Pool,
	consumer api.ConsumerAPI,
	config adaptermcp.Config,
) (*polaristoolset.ToolSet, error) {
	discoverCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return polaristoolset.New(discoverCtx, pool, consumer, config)
}

// runChat runs the question-driven monitoring example. The process hosts an
// LLM Agent with MCP tools discovered through Polaris, registers it over A2A,
// and asks it questions through a local A2A caller backed by the same SDK
// context. Every question therefore reports both the A2A Agent call and the
// MCP tool calls made by the model.
func runChat(
	ctx context.Context,
	opts options,
	cfg polarisconfig.Configuration,
	prom *polarisprom.Config,
) (retErr error) {
	server := strings.TrimSpace(opts.server)
	if server == "" {
		return errors.New("question mode requires -server or POLARIS_SERVER")
	}
	discoverAddress := net.JoinHostPort(server, strconv.Itoa(opts.polarisPort))
	if addresses := cfg.GetGlobal().GetServerConnector().GetAddresses(); len(addresses) > 0 &&
		strings.TrimSpace(addresses[0]) != "" {
		discoverAddress = addresses[0]
	}
	host := strings.TrimSpace(opts.host)
	if host == "" {
		resolved, err := localip.LocalHost(discoverAddress, opts.timeout)
		if err != nil {
			return fmt.Errorf("detect local host: %w", err)
		}
		host = resolved
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(opts.port)))
	if err != nil {
		return fmt.Errorf("listen A2A Agent: %w", err)
	}
	defer func() { _ = listener.Close() }()
	actualPort := listener.Addr().(*net.TCPAddr).Port

	sdk, err := api.InitContextByConfig(cfg)
	if err != nil {
		return fmt.Errorf("create Polaris SDK: %w", err)
	}
	defer sdk.Destroy()
	logPushContext(sdk, prom)

	consumer := api.NewConsumerAPIByContext(sdk)
	mcpConfig := adaptermcp.DefaultConfig()
	mcpConfig.Namespace = opts.namespace
	mcpConfig.Service = opts.mcpService
	mcpConfig.Timeout = opts.timeout
	mcpConfig.ProtocolVersion = trpcmcp.ProtocolVersion_2025_03_26
	pool, err := adaptermcp.NewPool(adaptermcp.PoolConfig{
		Config:   mcpConfig,
		Consumer: consumer,
		Reporter: consumer,
	})
	if err != nil {
		return fmt.Errorf("create MCP pool: %w", err)
	}
	defer func() { _ = pool.Close() }()
	tools, err := discoverChatTools(ctx, opts.timeout, pool, consumer, mcpConfig)
	if err != nil {
		return fmt.Errorf("discover MCP tools: %w", err)
	}
	defer func() { _ = tools.Close() }()
	cardTools := tools.Tools(ctx)
	log.Printf("MCP tools discovered through Polaris: %s", toolNames(cardTools))

	if strings.TrimSpace(opts.apiKey) == "" {
		log.Printf("No LLM API key configured; set -api-key or OPENAI_API_KEY if the model endpoint requires one")
	}
	var modelOptions []openai.Option
	if opts.apiKey != "" {
		modelOptions = append(modelOptions, openai.WithAPIKey(opts.apiKey))
	}
	if opts.baseURL != "" {
		modelOptions = append(modelOptions, openai.WithBaseURL(opts.baseURL))
	}
	llm := openai.New(opts.model, modelOptions...)

	localAgent := llmagent.New(
		opts.agentService,
		llmagent.WithModel(llm),
		llmagent.WithDescription(chatAgentDescription),
		llmagent.WithInstruction(chatAgentInstruction),
		llmagent.WithGenerationConfig(model.GenerationConfig{
			MaxTokens:   intPointer(1024),
			Temperature: floatPointer(0.2),
			Stream:      true,
		}),
		llmagent.WithToolSets([]tool.ToolSet{tools}),
		llmagent.WithToolSetToolNameMode(tools.Name(), tool.ToolSetToolNameModeOriginal),
	)
	localRunner := runner.NewRunner(opts.agentService, localAgent)
	defer func() { _ = localRunner.Close() }()

	agentCfg := adapterconfig.DefaultConfig()
	agentCfg.Namespace = opts.namespace
	agentCfg.ServiceName = opts.agentService
	agentCfg.AgentName = opts.agentService
	agentCfg.AgentVersion = opts.version
	agentCfg.Description = chatAgentDescription
	agentCfg.AdvertiseHost = host
	agentCfg.AdvertisePort = actualPort
	agentCfg.RegistrationPort = opts.registrationPort
	agentCfg.A2APath = "/a2a"
	agentCfg.Streaming = true
	agentCfg.EnsureService = true
	agentCfg.PolarisRequestTimeout = opts.timeout

	agentAPI := demo.NewAgentAPI(sdk, server, opts.consolePort, opts.timeout)
	defer agentAPI.Destroy()
	runtime, err := adapteragent.New(
		adapteragent.WithConfig(agentCfg),
		adapteragent.WithSDKContext(sdk),
		adapteragent.WithAgentAPI(agentAPI),
		adapteragent.WithCardTools(cardTools...),
	)
	if err != nil {
		return fmt.Errorf("create Agent Runtime: %w", err)
	}
	defer func() { _ = runtime.Close(context.Background()) }()
	if err := runtime.Prepare(ctx); err != nil {
		return fmt.Errorf("prepare Agent Runtime: %w", err)
	}
	snapshot, err := runtime.RegistrationSnapshot()
	if err != nil {
		return fmt.Errorf("read registration snapshot: %w", err)
	}

	serverCtx, stopServer := context.WithCancel(ctx)
	serveDone := make(chan struct{})
	var serveErr error
	go func() {
		serveErr = demo.ServeA2A(serverCtx, sdk, runtime, localRunner, listener, demo.ProviderOptions{
			Namespace:        opts.namespace,
			Service:          opts.agentService,
			Version:          opts.version,
			Host:             host,
			RegistrationPort: snapshot.RegistrationPort,
			TTL:              snapshot.TTL,
		})
		close(serveDone)
	}()
	// Registered after the SDK, pool and runtime defers so it runs first:
	// stop the A2A server and wait for deregistration before closing resources.
	defer func() {
		stopServer()
		<-serveDone
		if retErr == nil && serveErr != nil &&
			!errors.Is(serveErr, http.ErrServerClosed) && !errors.Is(serveErr, context.Canceled) {
			retErr = serveErr
		}
	}()

	log.Printf("Chat Agent ready: namespace=%s service=%s endpoint=http://%s/a2a",
		opts.namespace, opts.agentService, net.JoinHostPort(host, strconv.Itoa(actualPort)))

	resolver := adapternaming.NewResolver(adapternaming.ResolverOptions{
		Namespace: opts.namespace,
		Service:   opts.agentService,
		Timeout:   opts.timeout,
		Lister:    consumer,
	})
	defer func() { _ = resolver.Close() }()

	deadline := time.Now().Add(opts.timeout)
	var remote agent.Agent
	for {
		select {
		case <-serveDone:
			if serveErr == nil {
				serveErr = errors.New("A2A server stopped before the Agent was discovered")
			}
			return fmt.Errorf("serve Chat Agent: %w", serveErr)
		case <-ctx.Done():
			return nil
		default:
		}
		discoverCtx, cancel := context.WithTimeout(ctx, opts.timeout)
		candidate, err := resolver.NewRemoteAgent(
			discoverCtx, "monitoring-example", demo.ClientFactory(opts.timeout, opts.stream))
		cancel()
		if err == nil {
			remote = candidate
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("discover Chat Agent %s/%s: %w", opts.namespace, opts.agentService, err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-serveDone:
			if serveErr == nil {
				serveErr = errors.New("A2A server stopped before the Agent was discovered")
			}
			return fmt.Errorf("serve Chat Agent: %w", serveErr)
		case <-time.After(250 * time.Millisecond):
		}
	}

	session := &chatSession{remote: remote, timeout: opts.timeout}
	if opts.triggerAddr != "" {
		runner := calltrigger.NewRunner(func(ctx context.Context) error {
			_, err := session.ask(ctx, session.lastQuestionOrDefault())
			return err
		})
		if err := calltrigger.Start(ctx, opts.triggerAddr, runner); err != nil {
			return err
		}
	}
	if opts.chatAddr != "" {
		if err := startChatServer(ctx, opts.chatAddr, session); err != nil {
			return err
		}
	}

	if opts.question != "" {
		reply, err := session.ask(ctx, opts.question)
		if err != nil {
			return fmt.Errorf("ask %q: %w", opts.question, err)
		}
		log.Printf("Assistant: %s", reply)
	}
	if opts.interactive {
		if err := interactiveLoop(ctx, session); err != nil {
			return err
		}
		if opts.chatAddr == "" && opts.triggerAddr == "" {
			return nil
		}
	}
	log.Printf("Chat monitoring ready; press Ctrl+C to stop.")
	select {
	case <-ctx.Done():
		return nil
	case <-serveDone:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return fmt.Errorf("serve Chat Agent: %w", serveErr)
		}
		return nil
	}
}

type chatSession struct {
	remote  agent.Agent
	timeout time.Duration

	mu   sync.Mutex
	last string
}

var errChatBusy = errors.New("a question is already running")

type questionAnswerer interface {
	tryAsk(ctx context.Context, question string) (string, error)
}

func (s *chatSession) ask(ctx context.Context, question string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.askLocked(ctx, question)
}

func (s *chatSession) tryAsk(ctx context.Context, question string) (string, error) {
	if !s.mu.TryLock() {
		return "", errChatBusy
	}
	defer s.mu.Unlock()
	return s.askLocked(ctx, question)
}

func (s *chatSession) askLocked(ctx context.Context, question string) (string, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return "", errors.New("question must not be empty")
	}
	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	events, err := s.remote.Run(callCtx, demo.Invocation(question))
	if err != nil {
		return "", fmt.Errorf("invoke Agent: %w", err)
	}
	reply, err := collectReply(callCtx, events)
	if err != nil {
		return "", err
	}
	s.last = question
	return reply, nil
}

func (s *chatSession) lastQuestionOrDefault() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == "" {
		return defaultQuestion
	}
	return s.last
}

func collectReply(ctx context.Context, events <-chan *event.Event) (string, error) {
	if events == nil {
		return "", errors.New("agent returned no event stream")
	}
	var final, deltas strings.Builder
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case evt, ok := <-events:
			if !ok {
				return replyText(final.String(), deltas.String())
			}
			if evt == nil || evt.Response == nil {
				continue
			}
			if evt.Error != nil {
				return "", fmt.Errorf("agent error: %s", evt.Error.Message)
			}
			for _, choice := range evt.Choices {
				if evt.IsPartial {
					if isToolMessage(choice.Delta) {
						continue
					}
					deltas.WriteString(choice.Delta.Content)
					continue
				}
				if isToolMessage(choice.Message) {
					continue
				}
				final.WriteString(choice.Message.Content)
			}
			if evt.IsFinalResponse() {
				return replyText(final.String(), deltas.String())
			}
		}
	}
}

func isToolMessage(message model.Message) bool {
	return message.Role == model.RoleTool || message.ToolID != "" || message.ToolName != ""
}

func replyText(final, deltas string) (string, error) {
	text := final
	if text == "" {
		text = deltas
	}
	if text == "" {
		return "", errors.New("agent returned no text")
	}
	return text, nil
}

func interactiveLoop(ctx context.Context, session *chatSession) error {
	log.Printf("Interactive chat started; type /exit to quit")
	scanner := bufio.NewScanner(os.Stdin)
	for {
		fmt.Print("You: ")
		if !scanner.Scan() {
			return scanner.Err()
		}
		question := strings.TrimSpace(scanner.Text())
		switch strings.ToLower(question) {
		case "":
			continue
		case "/exit", "exit", "/quit", "quit":
			return nil
		}
		reply, err := session.ask(ctx, question)
		if err != nil {
			log.Printf("Question failed: %v", err)
			continue
		}
		log.Printf("Assistant: %s", reply)
	}
}

type chatRequest struct {
	Message  string `json:"message"`
	Question string `json:"question"`
}

type chatResponse struct {
	Status    string  `json:"status"`
	Reply     string  `json:"reply,omitempty"`
	ElapsedMS float64 `json:"elapsed_ms,omitempty"`
	Error     string  `json:"error,omitempty"`
}

func newChatHandler(ctx context.Context, answerer questionAnswerer) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/chat", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeChatJSON(w, http.StatusMethodNotAllowed, chatResponse{
				Status: "error",
				Error:  "use POST /chat",
			})
			return
		}
		question, err := decodeChatQuestion(r)
		if err != nil {
			writeChatJSON(w, http.StatusBadRequest, chatResponse{Status: "error", Error: err.Error()})
			return
		}
		started := time.Now()
		reply, err := answerer.tryAsk(ctx, question)
		switch {
		case errors.Is(err, errChatBusy):
			writeChatJSON(w, http.StatusConflict, chatResponse{Status: "busy", Error: err.Error()})
		case err != nil:
			log.Printf("Chat question failed: %v", err)
			writeChatJSON(w, http.StatusInternalServerError, chatResponse{Status: "error", Error: err.Error()})
		default:
			elapsed := elapsedMillis(started)
			log.Printf("Chat question answered in %.3f ms", elapsed)
			writeChatJSON(w, http.StatusOK, chatResponse{Status: "ok", Reply: reply, ElapsedMS: elapsed})
		}
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeChatJSON(w, http.StatusMethodNotAllowed, chatResponse{
				Status: "error",
				Error:  "use GET /healthz",
			})
			return
		}
		writeChatJSON(w, http.StatusOK, chatResponse{Status: "ok"})
	})
	return mux
}

func decodeChatQuestion(r *http.Request) (string, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("read request body: %w", err)
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "application/json" {
		var request chatRequest
		if err := json.Unmarshal(body, &request); err != nil {
			return "", fmt.Errorf("decode JSON body: %w", err)
		}
		question := request.Message
		if strings.TrimSpace(question) == "" {
			question = request.Question
		}
		question = strings.TrimSpace(question)
		if question == "" {
			return "", errors.New("question must not be empty")
		}
		return question, nil
	}
	question := strings.TrimSpace(string(body))
	if question == "" {
		return "", errors.New("question must not be empty")
	}
	return question, nil
}

func writeChatJSON(w http.ResponseWriter, status int, body chatResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func elapsedMillis(started time.Time) float64 {
	return float64(time.Since(started).Nanoseconds()) / float64(time.Millisecond)
}

func startChatServer(ctx context.Context, addr string, answerer questionAnswerer) error {
	target, err := calltrigger.LoopbackHost(addr)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", target)
	if err != nil {
		return fmt.Errorf("listen on chat address %q: %w", addr, err)
	}
	server := &http.Server{
		Handler:           newChatHandler(ctx, answerer),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("Chat server stopped: %v", err)
		}
	}()
	log.Printf("Chat ready: curl -sS -X POST http://%s/chat -H 'Content-Type: application/json' -d '{\"message\":\"What is the weather in Shenzhen?\"}'",
		listener.Addr().String())
	return nil
}

func toolNames(tools []tool.Tool) string {
	names := make([]string, 0, len(tools))
	for _, item := range tools {
		if item == nil {
			continue
		}
		if declaration := item.Declaration(); declaration != nil && declaration.Name != "" {
			names = append(names, declaration.Name)
		}
	}
	if len(names) == 0 {
		return "(none)"
	}
	return strings.Join(names, ", ")
}
