//go:build integration

/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package skill_test

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	agentskill "trpc.group/trpc-go/trpc-agent-go/skill"
	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	adapteragentapi "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentapi"
	adapteragentcard "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentcard"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/integration/internal/harness"
)

func TestPublishedSkillInstallAndModelInjection(t *testing.T) {
	cfg := harness.Load(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	service := cfg.Unique("skill-published-agent")
	sdk, sharedSkill, err := cfg.ConnectSharedSkill()
	if err != nil {
		t.Fatalf("connect shared Skill: %v", err)
	}
	t.Cleanup(sdk.Destroy)
	skillName := sharedSkill.Name
	skillVersion := sharedSkill.Version

	if err := cfg.EnsureService(service, model.ServiceTypeAIAgent); err != nil {
		t.Fatalf("ensure AI_AGENT service: %v", err)
	}
	t.Cleanup(func() {
		if err := cfg.DeleteService(service, model.ServiceTypeAIAgent); err != nil {
			t.Logf("delete service %s: %v", service, err)
		}
	})

	host := cfg.LocalHost(t)
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	port := listener.Addr().(*net.TCPAddr).Port

	cfgProvider := adapterconfig.DefaultConfig()
	cfgProvider.Namespace = cfg.Namespace
	cfgProvider.ServiceName = service
	cfgProvider.AgentName = service
	cfgProvider.AgentVersion = "v1.0.0"
	cfgProvider.AdvertiseHost = host
	cfgProvider.AdvertisePort = port
	cfgProvider.A2APath = "/a2a"
	cfgProvider.Streaming = true
	cfgProvider.SkillMode = adapterconfig.SkillModeNames
	cfgProvider.SkillRefs = []adapterconfig.SkillRef{{
		Namespace: cfg.Namespace,
		Name:      skillName,
		Version:   skillVersion,
	}}
	cfgProvider.SkillCacheDir = t.TempDir()
	cfgProvider.PolarisRequestTimeout = cfg.RequestTimeout

	runtime, err := adapteragent.New(
		adapteragent.WithConfig(cfgProvider),
		adapteragent.WithSDKContext(sdk),
	)
	if err != nil {
		t.Fatalf("create provider Runtime: %v", err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	if err := runtime.Prepare(ctx); err != nil {
		t.Fatalf("prepare provider Runtime: %v", err)
	}
	repository, err := runtime.SkillRepository()
	if err != nil {
		t.Fatalf("read Skill repository: %v", err)
	}
	if repository == nil {
		t.Fatal("Skill repository is nil")
	}

	scripted := &harness.ScriptedSkillModel{
		SkillName:    skillName,
		ExpectedText: sharedSkill.ProbeText(),
	}
	localAgent := llmagent.New(
		service,
		llmagent.WithModel(scripted),
		llmagent.WithDescription("Skill integration Agent"),
		llmagent.WithInstruction("Load the matching Skill before answering."),
		llmagent.WithSkills(repository),
	)
	localRunner := runner.NewRunner(service, localAgent)
	t.Cleanup(func() { _ = localRunner.Close() })
	harness.StartA2A(t, runtime, localRunner, listener)

	snapshot, err := runtime.RegistrationSnapshot()
	if err != nil {
		t.Fatalf("read registration snapshot: %v", err)
	}
	harness.RegisterProvider(
		t, sdk, cfg.Namespace, service, "v1.0.0",
		host, snapshot.RegistrationPort, snapshot.TTL,
	)
	consumer := api.NewConsumerAPIByContext(sdk)
	var instance model.Instance
	err = harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		timeout := 2 * time.Second
		request := &api.GetInstancesRequest{GetInstancesRequest: model.GetInstancesRequest{
			Namespace:       cfg.Namespace,
			Service:         service,
			SkipRouteFilter: true,
			Timeout:         &timeout,
		}}
		request.SetRetryCount(0)
		response, err := consumer.GetInstances(request)
		if err != nil {
			return err
		}
		var healthy []model.Instance
		for _, item := range response.GetInstances() {
			if item != nil && item.IsHealthy() && !item.IsIsolated() {
				healthy = append(healthy, item)
			}
		}
		if len(healthy) != 1 {
			return fmt.Errorf("healthy Skill Agent instances=%d, want 1", len(healthy))
		}
		instance = healthy[0]
		return nil
	})
	if err != nil {
		t.Fatalf("wait for Skill Agent instance: %v", err)
	}
	metadata := instance.GetMetadata()
	if got := metadata[model.MetadataKeyAIAgentName]; got != service {
		t.Errorf("ai-agent-name=%q, want %q", got, service)
	}
	if got := metadata[model.MetadataKeyAIAgentCard]; !strings.Contains(got, service) {
		t.Errorf("ai-agent-card does not contain %q", service)
	}
	if got := metadata[model.MetadataKeyA2AVersion]; got != "1.0" {
		t.Errorf("ai-a2a-version=%q, want 1.0", got)
	}
	if got := instance.GetVersion(); got != "v1.0.0" {
		t.Errorf("instance version=%q, want v1.0.0", got)
	}
	if got := instance.GetPort(); got != uint32(snapshot.RegistrationPort) {
		t.Errorf("instance port=%d, want %d", got, snapshot.RegistrationPort)
	}
	if got := instance.GetProtocol(); got != "" {
		t.Errorf("instance protocol=%q, want empty", got)
	}

	consumerConfig := adapterconfig.DefaultConfig()
	consumerConfig.Namespace = cfg.Namespace
	consumerConfig.ServiceName = service
	consumerConfig.AgentName = service
	consumerConfig.RegistryEnabled = false
	consumerConfig.DiscoveryEnabled = true
	consumerConfig.PolarisRequestTimeout = cfg.RequestTimeout
	consumerRuntime, err := adapteragent.New(
		adapteragent.WithConfig(consumerConfig),
		adapteragent.WithSDKContext(sdk),
	)
	if err != nil {
		t.Fatalf("create consumer Runtime: %v", err)
	}
	t.Cleanup(func() { _ = consumerRuntime.Close(context.Background()) })
	if err := consumerRuntime.Prepare(ctx); err != nil {
		t.Fatalf("prepare consumer Runtime: %v", err)
	}

	var remoteAgent agent.Agent
	err = harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		created, err := consumerRuntime.NewRemoteAgentWithBinding(
			ctx,
			"skill-e2e-caller",
			"JSONRPC",
			harness.ClientFactory(cfg.RequestTimeout, false),
		)
		if err != nil {
			return err
		}
		remoteAgent = created
		return nil
	})
	if err != nil {
		t.Fatalf("discover Skill Agent: %v", err)
	}

	var reply string
	err = harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		text, _, err := harness.Invoke(ctx, remoteAgent, "Give me the integration mark.")
		if err != nil {
			return err
		}
		if text != "skill-loaded" {
			return fmt.Errorf("unexpected Skill Agent reply %q", text)
		}
		reply = text
		return nil
	})
	if err != nil {
		t.Fatalf("invoke Skill Agent: %v", err)
	}
	if !scripted.SawBody.Load() {
		t.Fatal("shared Skill body did not reach the model request")
	}
	if scripted.Calls.Load() < 2 {
		t.Fatalf("model was called %d time(s), want at least 2", scripted.Calls.Load())
	}
	t.Logf("Skill Agent reply: %s, model calls=%d", reply, scripted.Calls.Load())
	harness.KeepIfRequested(t)
}

func TestMountedSkillLoadedBeforeRegistration(t *testing.T) {
	cfg := harness.Load(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	service := cfg.Unique("skill-mounted-agent")
	sdk, sharedSkill, err := cfg.ConnectSharedSkill()
	if err != nil {
		t.Fatalf("connect shared Skill: %v", err)
	}
	t.Cleanup(sdk.Destroy)
	skillName := sharedSkill.Name
	skillVersion := sharedSkill.Version

	if err := cfg.EnsureService(service, model.ServiceTypeAIAgent); err != nil {
		t.Fatalf("ensure AI_AGENT service: %v", err)
	}
	t.Cleanup(func() {
		if err := cfg.DeleteService(service, model.ServiceTypeAIAgent); err != nil {
			t.Logf("delete service %s: %v", service, err)
		}
	})

	admin := adapteragentapi.NewByContext(
		sdk,
		adapteragentapi.WithConsole([]string{cfg.ConsoleAddress()}, cfg.ConsoleToken, cfg.RequestTimeout),
	)
	t.Cleanup(admin.Destroy)
	skillRef := adapterconfig.SkillRef{Namespace: cfg.Namespace, Name: skillName, Version: skillVersion}
	mounted, err := admin.MountSkills(&adapteragentapi.MountSkillsRequest{
		MountAgentSkillsRequest: adapteragentapi.MountAgentSkillsRequest{
			Namespace: cfg.Namespace,
			Service:   service,
			Skills: []model.AgentSkill{{
				ID:      skillRef.ID(),
				Name:    skillName,
				Version: skillVersion,
			}},
		},
	})
	if err != nil {
		t.Fatalf("mount Skill before provider registration: %v", err)
	}
	if got := mountedSkill(mounted, skillRef.ID()); got == nil {
		t.Fatalf("mounted Skill %s missing from Agent service response: %+v", skillRef.ID(), mounted)
	}

	host := cfg.LocalHost(t)
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	port := listener.Addr().(*net.TCPAddr).Port

	providerConfig := adapterconfig.DefaultConfig()
	providerConfig.Namespace = cfg.Namespace
	providerConfig.ServiceName = service
	providerConfig.AgentName = service
	providerConfig.AgentVersion = "v1.0.0"
	providerConfig.AdvertiseHost = host
	providerConfig.AdvertisePort = port
	providerConfig.A2APath = "/a2a"
	providerConfig.Streaming = true
	providerConfig.SkillMode = adapterconfig.SkillModeMounted
	providerConfig.SkillCacheDir = t.TempDir()
	providerConfig.SkillListRefresh = 200 * time.Millisecond
	providerConfig.PolarisRequestTimeout = cfg.RequestTimeout

	runtime, err := adapteragent.New(
		adapteragent.WithConfig(providerConfig),
		adapteragent.WithSDKContext(sdk),
		adapteragent.WithAgentAPI(admin),
	)
	if err != nil {
		t.Fatalf("create provider Runtime: %v", err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	if err := runtime.Prepare(ctx); err != nil {
		t.Fatalf("prepare provider Runtime: %v", err)
	}
	repository, err := runtime.SkillRepository()
	if err != nil {
		t.Fatalf("read Skill repository: %v", err)
	}
	if repository == nil {
		t.Fatal("Skill repository is nil")
	}
	summaries := repository.Summaries()
	if len(summaries) != 1 || summaries[0].Name != skillName {
		t.Fatalf("pre-mounted Skill repository=%+v, want [%s]", summaries, skillName)
	}

	localAgent := &harness.SkillCommandAgent{
		Name: service,
		Repository: func() agentskill.Repository {
			repo, err := runtime.SkillRepository()
			if err != nil {
				return nil
			}
			return repo
		},
	}
	localRunner := runner.NewRunner(service, localAgent)
	t.Cleanup(func() { _ = localRunner.Close() })
	harness.StartA2A(t, runtime, localRunner, listener)

	snapshot, err := runtime.RegistrationSnapshot()
	if err != nil {
		t.Fatalf("read registration snapshot: %v", err)
	}
	harness.RegisterProvider(
		t, sdk, cfg.Namespace, service, "v1.0.0",
		host, snapshot.RegistrationPort, snapshot.TTL,
	)

	consumer := api.NewConsumerAPIByContext(sdk)
	instance := waitHealthyInstance(t, ctx, cfg, consumer, service)
	metadata := instance.GetMetadata()
	if got := metadata[model.MetadataKeyAIAgentName]; got != service {
		t.Errorf("ai-agent-name=%q, want %q", got, service)
	}
	if got := metadata[model.MetadataKeyA2AVersion]; got != "1.0" {
		t.Errorf("ai-a2a-version=%q, want 1.0", got)
	}
	instanceID := instance.GetId()
	registrationPort := instance.GetPort()
	if registrationPort != uint32(snapshot.RegistrationPort) {
		t.Fatalf("registered Agent registration port=%d, want %d", registrationPort, snapshot.RegistrationPort)
	}
	businessPort := agentCardBusinessPort(t, metadata)
	if businessPort != port {
		t.Fatalf("AgentCard business port=%d, want %d", businessPort, port)
	}
	if businessPort == int(registrationPort) {
		t.Fatalf("business port %d must differ from registration port %d", businessPort, registrationPort)
	}

	remoteAgent := discoverSkillAgent(t, ctx, cfg, sdk, service, "mounted-skill-e2e-caller")
	listing := invokeChecked(t, ctx, cfg, remoteAgent, "/skill-list", func(text string) error {
		if text != skillName {
			return fmt.Errorf("/skill-list=%q, want %q", text, skillName)
		}
		return nil
	})
	bodyReply := invokeChecked(t, ctx, cfg, remoteAgent, "/skill "+skillName, func(text string) error {
		return validateSkillReply(text, skillName, sharedSkill.ProbeText())
	})
	t.Logf("pre-mounted Skill %s loaded before registration: /skill-list=%q body_bytes=%d",
		skillName, listing, len(bodyReply))

	current := waitHealthyInstance(t, ctx, cfg, consumer, service)
	if current.GetId() != instanceID {
		t.Fatalf("instance ID changed after Skill use: before=%q after=%q", instanceID, current.GetId())
	}
	if current.GetHost() != host {
		t.Fatalf("instance host changed after Skill use: before=%q after=%q", host, current.GetHost())
	}
	if current.GetPort() != registrationPort {
		t.Fatalf("registration port changed after Skill use: before=%d after=%d", registrationPort, current.GetPort())
	}
	currentBusinessPort := agentCardBusinessPort(t, current.GetMetadata())
	if currentBusinessPort != businessPort {
		t.Fatalf("business port changed after Skill use: before=%d after=%d", businessPort, currentBusinessPort)
	}
	t.Logf("pre-mounted Skill effective on same instance: instance=%s registrationPort=%d businessPort=%d",
		instanceID, registrationPort, currentBusinessPort)
	harness.KeepIfRequested(t)
}

func TestConsoleAgentSkillRepeatedCalls(t *testing.T) {
	cfg := harness.Load(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	service := cfg.Unique("skill-console-agent")
	sdk, sharedSkill, err := cfg.ConnectSharedSkill()
	if err != nil {
		t.Fatalf("connect shared Skill: %v", err)
	}
	t.Cleanup(sdk.Destroy)
	skillName := sharedSkill.Name
	skillVersion := sharedSkill.Version
	if err := cfg.EnsureService(service, model.ServiceTypeAIAgent); err != nil {
		t.Fatalf("ensure AI_AGENT service: %v", err)
	}
	t.Cleanup(func() {
		if err := cfg.DeleteService(service, model.ServiceTypeAIAgent); err != nil {
			t.Logf("delete service %s: %v", service, err)
		}
	})

	host := cfg.LocalHost(t)
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	port := listener.Addr().(*net.TCPAddr).Port

	providerConfig := adapterconfig.DefaultConfig()
	providerConfig.Namespace = cfg.Namespace
	providerConfig.ServiceName = service
	providerConfig.AgentName = service
	providerConfig.AgentVersion = "v1.0.0"
	providerConfig.AdvertiseHost = host
	providerConfig.AdvertisePort = port
	providerConfig.A2APath = "/a2a"
	providerConfig.Streaming = true
	providerConfig.SkillMode = adapterconfig.SkillModeNames
	providerConfig.SkillRefs = []adapterconfig.SkillRef{{
		Namespace: cfg.Namespace,
		Name:      skillName,
		Version:   skillVersion,
	}}
	providerConfig.SkillCacheDir = t.TempDir()
	providerConfig.PolarisRequestTimeout = cfg.RequestTimeout

	runtime, err := adapteragent.New(
		adapteragent.WithConfig(providerConfig),
		adapteragent.WithSDKContext(sdk),
	)
	if err != nil {
		t.Fatalf("create provider Runtime: %v", err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	if err := runtime.Prepare(ctx); err != nil {
		t.Fatalf("prepare provider Runtime: %v", err)
	}
	repository, err := runtime.SkillRepository()
	if err != nil || repository == nil {
		t.Fatalf("Skill repository unavailable: repo=%v err=%v", repository, err)
	}
	if summaries := repository.Summaries(); len(summaries) != 1 || summaries[0].Name != skillName {
		t.Fatalf("installed Skill repository=%+v, want [%s]", summaries, skillName)
	}

	localAgent := &harness.SkillCommandAgent{
		Name: service,
		Repository: func() agentskill.Repository {
			repo, err := runtime.SkillRepository()
			if err != nil {
				return nil
			}
			return repo
		},
	}
	localRunner := runner.NewRunner(service, localAgent)
	t.Cleanup(func() { _ = localRunner.Close() })
	harness.StartA2A(t, runtime, localRunner, listener)

	snapshot, err := runtime.RegistrationSnapshot()
	if err != nil {
		t.Fatalf("read registration snapshot: %v", err)
	}
	harness.RegisterProvider(
		t, sdk, cfg.Namespace, service, "v1.0.0",
		host, snapshot.RegistrationPort, snapshot.TTL,
	)
	consumer := api.NewConsumerAPIByContext(sdk)
	instance := waitHealthyInstance(t, ctx, cfg, consumer, service)
	instanceID := instance.GetId()
	registrationPort := instance.GetPort()
	businessPort := agentCardBusinessPort(t, instance.GetMetadata())

	remoteAgent := discoverSkillAgent(t, ctx, cfg, sdk, service, "skill-console-e2e-caller")
	messages := []string{"/skill-list", "/skill " + skillName, "/skill-list", "/skill " + skillName}
	for index, message := range messages {
		reply := invokeChecked(t, ctx, cfg, remoteAgent, message, func(text string) error {
			if message == "/skill-list" {
				if text != skillName {
					return fmt.Errorf("request %d /skill-list=%q, want %q", index, text, skillName)
				}
				return nil
			}
			return validateSkillReply(text, skillName, sharedSkill.ProbeText())
		})
		t.Logf("console Agent request %d %q -> %d bytes", index+1, message, len(reply))
	}

	current := waitHealthyInstance(t, ctx, cfg, consumer, service)
	if current.GetId() != instanceID || current.GetPort() != registrationPort {
		t.Fatalf("repeat calls changed instance: before=%s/%d after=%s/%d",
			instanceID, registrationPort, current.GetId(), current.GetPort())
	}
	if got := agentCardBusinessPort(t, current.GetMetadata()); got != businessPort {
		t.Fatalf("repeat calls changed business port: before=%d after=%d", businessPort, got)
	}
	t.Logf("console Agent reused installed Skill cache across %d requests on instance %s",
		len(messages), instanceID)
	harness.KeepIfRequested(t)
}

func discoverSkillAgent(
	t *testing.T,
	ctx context.Context,
	cfg *harness.Config,
	sdk api.SDKContext,
	service, caller string,
) agent.Agent {
	t.Helper()
	consumerConfig := adapterconfig.DefaultConfig()
	consumerConfig.Namespace = cfg.Namespace
	consumerConfig.ServiceName = service
	consumerConfig.AgentName = service
	consumerConfig.RegistryEnabled = false
	consumerConfig.DiscoveryEnabled = true
	consumerConfig.PolarisRequestTimeout = cfg.RequestTimeout
	consumerRuntime, err := adapteragent.New(
		adapteragent.WithConfig(consumerConfig),
		adapteragent.WithSDKContext(sdk),
	)
	if err != nil {
		t.Fatalf("create consumer Runtime: %v", err)
	}
	t.Cleanup(func() { _ = consumerRuntime.Close(context.Background()) })
	if err := consumerRuntime.Prepare(ctx); err != nil {
		t.Fatalf("prepare consumer Runtime: %v", err)
	}
	var remoteAgent agent.Agent
	err = harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		created, err := consumerRuntime.NewRemoteAgentWithBinding(
			ctx, caller, "JSONRPC", harness.ClientFactory(cfg.RequestTimeout, false),
		)
		if err != nil {
			return err
		}
		remoteAgent = created
		return nil
	})
	if err != nil {
		t.Fatalf("discover Skill Agent %s: %v", service, err)
	}
	return remoteAgent
}

func invokeChecked(
	t *testing.T,
	ctx context.Context,
	cfg *harness.Config,
	remote agent.Agent,
	message string,
	check func(string) error,
) string {
	t.Helper()
	var reply string
	err := harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		text, _, err := harness.Invoke(ctx, remote, message)
		if err != nil {
			return err
		}
		if err := check(text); err != nil {
			return err
		}
		reply = text
		return nil
	})
	if err != nil {
		t.Fatalf("invoke %q: %v", message, err)
	}
	return reply
}

func validateSkillReply(reply, skillName, probe string) error {
	if !strings.HasPrefix(reply, skillName+"\n\n") {
		return fmt.Errorf("Skill reply=%q, want prefix %q", reply, skillName+"\n\n")
	}
	if strings.TrimSpace(strings.TrimPrefix(reply, skillName+"\n\n")) == "" {
		return fmt.Errorf("Skill reply has an empty body: %q", reply)
	}
	if probe != "" && !strings.Contains(reply, probe) {
		return fmt.Errorf("Skill reply does not contain body probe %q: %q", probe, reply)
	}
	return nil
}

func waitHealthyInstance(
	t *testing.T, ctx context.Context, cfg *harness.Config, consumer api.ConsumerAPI, service string,
) model.Instance {
	t.Helper()
	var instance model.Instance
	err := harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		timeout := 2 * time.Second
		request := &api.GetInstancesRequest{GetInstancesRequest: model.GetInstancesRequest{
			Namespace:       cfg.Namespace,
			Service:         service,
			SkipRouteFilter: true,
			Timeout:         &timeout,
		}}
		request.SetRetryCount(0)
		response, err := consumer.GetInstances(request)
		if err != nil {
			return err
		}
		var healthy []model.Instance
		for _, item := range response.GetInstances() {
			if item != nil && item.IsHealthy() && !item.IsIsolated() {
				healthy = append(healthy, item)
			}
		}
		if len(healthy) != 1 {
			return fmt.Errorf("healthy instances for %s=%d, want 1", service, len(healthy))
		}
		instance = healthy[0]
		return nil
	})
	if err != nil {
		t.Fatalf("wait for healthy instance: %v", err)
	}
	return instance
}

func mountedSkill(service *model.AgentService, skillID string) *model.AgentSkill {
	if service == nil {
		return nil
	}
	for _, extended := range service.ExtendedMetadata {
		if extended != nil && extended.Type == model.ExtendedMetadataSkill &&
			extended.AgentSkill != nil && extended.AgentSkill.ID == skillID {
			return extended.AgentSkill
		}
	}
	return nil
}

func mountedSkillCount(service *model.AgentService) int {
	if service == nil {
		return 0
	}
	count := 0
	for _, extended := range service.ExtendedMetadata {
		if extended != nil && extended.Type == model.ExtendedMetadataSkill && extended.AgentSkill != nil {
			count++
		}
	}
	return count
}

func agentCardBusinessPort(t *testing.T, metadata map[string]string) int {
	t.Helper()
	card, err := adapteragentcard.ParseAgentCard(metadata[model.MetadataKeyAIAgentCard])
	if err != nil {
		t.Fatalf("parse AgentCard metadata: %v", err)
	}
	interfaces := card.Interfaces()
	if len(interfaces) == 0 {
		t.Fatal("AgentCard has no interfaces")
	}
	parsed, err := url.Parse(interfaces[0].URL)
	if err != nil {
		t.Fatalf("parse AgentCard interface URL %q: %v", interfaces[0].URL, err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil || port <= 0 {
		t.Fatalf("AgentCard interface URL %q has no valid business port", interfaces[0].URL)
	}
	return port
}
