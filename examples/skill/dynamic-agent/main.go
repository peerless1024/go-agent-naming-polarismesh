/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package main runs a deterministic A2A Agent whose Skills are mounted on its
// AI_AGENT service after registration and reloaded without restarting.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	agentskill "trpc.group/trpc-go/trpc-agent-go/skill"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/examples/internal/demo"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/localip"
)

var (
	server           string
	polarisPort      int
	consolePort      int
	skillPort        int
	namespace        string
	serviceName      string
	version          string
	skillRefresh     time.Duration
	skillCache       string
	host             string
	port             int
	registrationPort int
	timeout          time.Duration
	debug            bool
)

func main() {
	initFlags()
	flag.Parse()
	if server == "" {
		log.Fatal("--server or POLARIS_SERVER is required")
	}
	demo.ConfigureLogging(debug)
	if debug {
		if err := api.SetLoggersLevel(api.DebugLog); err != nil {
			log.Printf("[WARN] enable Polaris debug logs: %v", err)
		}
	}
	ctx, stop := demo.SignalContext()
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	if skillRefresh <= 0 {
		return errors.New("skill refresh interval must be positive")
	}
	if host == "" {
		resolved, err := localip.LocalHost(net.JoinHostPort(server, fmt.Sprint(polarisPort)), timeout)
		if err != nil {
			return fmt.Errorf("detect local host: %w", err)
		}
		host = resolved
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer func() { _ = listener.Close() }()
	actualPort := listener.Addr().(*net.TCPAddr).Port

	sdk, err := demo.NewSDK(
		net.JoinHostPort(server, fmt.Sprint(polarisPort)),
		net.JoinHostPort(server, fmt.Sprint(skillPort)),
		true,
		timeout,
	)
	if err != nil {
		return fmt.Errorf("create Polaris SDK context: %w", err)
	}
	defer sdk.Destroy()
	agentAPI := demo.NewAgentAPI(sdk, server, consolePort, timeout)
	defer agentAPI.Destroy()

	cfg := adapterconfig.DefaultConfig()
	cfg.Namespace = namespace
	cfg.ServiceName = serviceName
	cfg.AgentName = serviceName
	cfg.AgentVersion = version
	cfg.Description = "A deterministic Agent whose Skills are mounted dynamically from Polaris"
	cfg.AdvertiseHost = host
	cfg.AdvertisePort = actualPort
	cfg.RegistrationPort = registrationPort
	cfg.A2APath = "/a2a"
	cfg.Streaming = true
	cfg.EnsureService = true
	cfg.SkillMode = adapterconfig.SkillModeMounted
	cfg.SkillCacheDir = skillCache
	cfg.SkillListRefresh = skillRefresh
	cfg.PolarisRequestTimeout = timeout

	runtime, err := adapteragent.New(
		adapteragent.WithConfig(cfg),
		adapteragent.WithSDKContext(sdk),
		adapteragent.WithAgentAPI(agentAPI),
	)
	if err != nil {
		return fmt.Errorf("create Runtime: %w", err)
	}
	defer func() { _ = runtime.Close(context.Background()) }()
	if err := runtime.Prepare(ctx); err != nil {
		return fmt.Errorf("prepare Runtime: %w", err)
	}
	repository, err := runtime.SkillRepository()
	if err != nil {
		return fmt.Errorf("read mounted Skill repository: %w", err)
	}
	if repository == nil {
		return errors.New("mounted Skill repository is nil")
	}

	localAgent := &skillCommandAgent{name: serviceName, repository: repository}
	localRunner := runner.NewRunner(serviceName, localAgent)
	defer func() { _ = localRunner.Close() }()

	snapshot, err := runtime.RegistrationSnapshot()
	if err != nil {
		return fmt.Errorf("read registration snapshot: %w", err)
	}
	log.Printf("Dynamic Skill Agent ready: namespace=%s service=%s endpoint=http://%s:%d/a2a mountedSkills=%d refresh=%s",
		namespace, serviceName, host, actualPort, len(repository.Summaries()), skillRefresh)
	log.Printf("Send /skill-list or /skill <name>; mount Skills on the AI_AGENT service to apply them without restart")
	return demo.ServeA2A(
		ctx,
		sdk,
		runtime,
		localRunner,
		listener,
		demo.ProviderOptions{
			Namespace:        namespace,
			Service:          serviceName,
			Version:          version,
			Host:             host,
			RegistrationPort: snapshot.RegistrationPort,
			TTL:              snapshot.TTL,
		},
	)
}

// skillCommandAgent is a deterministic A2A Agent that reads the dynamic Skill
// repository on every request. It supports /skill-list and /skill <name>.
type skillCommandAgent struct {
	name       string
	repository agentskill.Repository
}

// Info implements agent.Agent.
func (a *skillCommandAgent) Info() agent.Info {
	return agent.Info{Name: a.name, Description: "Deterministic dynamic mounted Skill Agent"}
}

// Tools implements agent.Agent.
func (*skillCommandAgent) Tools() []tool.Tool { return nil }

// SubAgents implements agent.Agent.
func (*skillCommandAgent) SubAgents() []agent.Agent { return nil }

// FindSubAgent implements agent.Agent.
func (*skillCommandAgent) FindSubAgent(string) agent.Agent { return nil }

// Run implements agent.Agent.
func (a *skillCommandAgent) Run(
	ctx context.Context,
	invocation *agent.Invocation,
) (<-chan *event.Event, error) {
	if invocation == nil {
		return nil, errors.New("invocation is required")
	}
	out := make(chan *event.Event, 4)
	go func() {
		defer close(out)
		reply := a.reply(strings.TrimSpace(invocation.Message.Content))
		emit := func(response *model.Response) bool {
			select {
			case out <- event.NewResponseEvent(invocation.InvocationID, a.name, response):
				return true
			case <-ctx.Done():
				return false
			}
		}
		if !emit(&model.Response{
			ID:   invocation.InvocationID,
			Done: true,
			Choices: []model.Choice{{
				Message: model.NewAssistantMessage(reply),
			}},
		}) {
			return
		}
		emit(&model.Response{
			Object: model.ObjectTypeRunnerCompletion,
			Done:   true,
		})
	}()
	return out, nil
}

func (a *skillCommandAgent) reply(message string) string {
	switch {
	case message == "/skill-list":
		if a.repository == nil {
			return "No skills"
		}
		summaries := a.repository.Summaries()
		if len(summaries) == 0 {
			return "No skills"
		}
		names := make([]string, 0, len(summaries))
		for _, summary := range summaries {
			names = append(names, summary.Name)
		}
		return strings.Join(names, "\n")
	case strings.HasPrefix(message, "/skill "):
		name := strings.TrimSpace(strings.TrimPrefix(message, "/skill "))
		if a.repository == nil {
			return "Skill not found: " + name
		}
		skill, err := a.repository.Get(name)
		if err != nil {
			return "Skill not found: " + name
		}
		return skill.Summary.Name + "\n\n" + skill.Body
	default:
		return "Echo: " + message
	}
}

func initFlags() {
	flag.StringVar(&server, "server", os.Getenv("POLARIS_SERVER"), "Polaris host")
	flag.IntVar(&polarisPort, "polaris-port", 8091, "Polaris Discovery gRPC port")
	flag.IntVar(&consolePort, "console-port", 8090, "Polaris Console HTTP port")
	flag.IntVar(&skillPort, "skill-port", 8094, "Polaris Skill gRPC port")
	flag.StringVar(&namespace, "namespace", "go-agent-naming-examples", "Polaris namespace")
	flag.StringVar(&serviceName, "service", "trpc.polaris.examples.dynamic-skill-agent", "A2A Agent service name")
	flag.StringVar(&version, "version", "v1.0.0", "Agent and instance version")
	flag.DurationVar(&skillRefresh, "skill-refresh", 500*time.Millisecond,
		"Interval for reloading Skills mounted on the AI_AGENT service")
	defaultSkillCache := filepath.Join(os.TempDir(), "trpc-agent-naming-polarismesh-dynamic-skill-cache")
	flag.StringVar(&skillCache, "skill-cache", defaultSkillCache, "Skill installation directory")
	flag.StringVar(&host, "host", "",
		"Listen and advertise host; defaults to the local IP that reaches the Polaris server")
	flag.IntVar(&port, "port", 18194, "A2A listen port; 0 chooses a free port")
	flag.IntVar(&registrationPort, "registration-port", 1, "Polaris registration port")
	flag.DurationVar(&timeout, "timeout", 30*time.Second, "Polaris request timeout")
	flag.BoolVar(&debug, "debug", false, "Enable debug logs")
}
