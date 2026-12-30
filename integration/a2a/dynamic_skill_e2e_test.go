//go:build integration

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
	"trpc.group/trpc-go/trpc-agent-go/runner"
	agentskill "trpc.group/trpc-go/trpc-agent-go/skill"
	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	adapteragentapi "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentapi"
	adapteragentcard "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentcard"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/integration/internal/harness"
)

func TestDynamicSkillMountAfterRegistration(t *testing.T) {
	cfg := harness.Load(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	service := cfg.Unique("a2a-dynamic-skill-agent")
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
	providerConfig.SkillMode = adapterconfig.SkillModeMounted
	providerConfig.SkillCacheDir = t.TempDir()
	providerConfig.SkillListRefresh = 200 * time.Millisecond
	providerConfig.PolarisRequestTimeout = cfg.RequestTimeout

	admin := adapteragentapi.NewByContext(
		sdk,
		adapteragentapi.WithConsole([]string{cfg.ConsoleAddress()}, cfg.ConsoleToken, cfg.RequestTimeout),
	)
	t.Cleanup(admin.Destroy)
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
	if got := len(repository.Summaries()); got != 0 {
		t.Fatalf("mounted Skill repository has %d entries before mount, want 0", got)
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
	instance := waitHealthyDynamicSkillInstance(t, ctx, cfg, consumer, service)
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
	instanceID := instance.GetId()
	if instanceID == "" {
		t.Fatal("registered Agent instance has an empty instance ID")
	}
	registrationPort := instance.GetPort()
	if registrationPort != uint32(snapshot.RegistrationPort) {
		t.Fatalf("registered Agent registration port=%d, want %d", registrationPort, snapshot.RegistrationPort)
	}
	businessPort := dynamicSkillBusinessPort(t, metadata)
	if businessPort != port {
		t.Fatalf("AgentCard business port=%d, want %d", businessPort, port)
	}
	if businessPort == int(registrationPort) {
		t.Fatalf("business port %d must differ from registration port %d", businessPort, registrationPort)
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
			"dynamic-skill-e2e-caller",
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
		t.Fatalf("discover dynamic Skill Agent: %v", err)
	}

	var initial string
	err = harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		text, _, err := harness.Invoke(ctx, remoteAgent, "/skill-list")
		if err != nil {
			return err
		}
		if text != "No skills" {
			return fmt.Errorf("/skill-list before mount=%q, want %q", text, "No skills")
		}
		initial = text
		return nil
	})
	if err != nil {
		t.Fatalf("invoke /skill-list before mount: %v", err)
	}
	t.Logf("/skill-list before mount: %q", initial)

	serviceReq := adapteragentapi.GetAgentServiceRequest{Namespace: cfg.Namespace, Service: service}
	before, err := admin.GetService(&adapteragentapi.GetServiceRequest{GetAgentServiceRequest: serviceReq})
	if err != nil {
		t.Fatalf("read Agent service before mount: %v", err)
	}
	if got := dynamicMountedSkillCount(before); got != 0 {
		t.Fatalf("Agent service has %d mounted Skills before mount, want 0", got)
	}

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
		t.Fatalf("mount Skill to Agent service: %v", err)
	}
	if got := dynamicMountedSkill(mounted, skillRef.ID()); got == nil {
		t.Fatalf("mounted Skill %s missing from Agent service response: %+v", skillRef.ID(), mounted)
	}
	after, err := admin.GetService(&adapteragentapi.GetServiceRequest{GetAgentServiceRequest: serviceReq})
	if err != nil {
		t.Fatalf("read Agent service after mount: %v", err)
	}
	if got := dynamicMountedSkill(after, skillRef.ID()); got == nil {
		t.Fatalf("mounted Skill %s is not visible on the Agent service", skillRef.ID())
	}
	if got := dynamicMountedSkillCount(after); got != 1 {
		t.Fatalf("Agent service has %d mounted Skills after mount, want 1", got)
	}
	t.Logf("mounted Skill %s to registered Agent service %s", skillRef.ID(), service)

	var listing string
	err = harness.Eventually(ctx, cfg.RequestTimeout, 200*time.Millisecond, func() error {
		text, _, err := harness.Invoke(ctx, remoteAgent, "/skill-list")
		if err != nil {
			return err
		}
		if text != skillName {
			return fmt.Errorf("/skill-list after mount=%q, want %q", text, skillName)
		}
		listing = text
		return nil
	})
	if err != nil {
		t.Fatalf("wait for mounted Skill /skill-list: %v", err)
	}
	t.Logf("Runtime repository loaded mounted Skill %s via periodic refresh: /skill-list=%q", skillName, listing)

	bodyReply, _, err := harness.Invoke(ctx, remoteAgent, "/skill "+skillName)
	if err != nil {
		t.Fatalf("invoke /skill %s: %v", skillName, err)
	}
	if !strings.HasPrefix(bodyReply, skillName+"\n\n") {
		t.Fatalf("/skill %s reply=%q, want prefix %q", skillName, bodyReply, skillName+"\n\n")
	}
	if probe := sharedSkill.ProbeText(); probe != "" && !strings.Contains(bodyReply, probe) {
		t.Fatalf("/skill %s reply does not contain shared Skill body probe %q: %q",
			skillName, probe, bodyReply)
	}

	current := waitHealthyDynamicSkillInstance(t, ctx, cfg, consumer, service)
	if current.GetId() != instanceID {
		t.Fatalf("instance ID changed after Skill mount: before=%q after=%q", instanceID, current.GetId())
	}
	if current.GetHost() != host {
		t.Fatalf("instance host changed after Skill mount: before=%q after=%q", host, current.GetHost())
	}
	if current.GetPort() != registrationPort {
		t.Fatalf("registration port changed after Skill mount: before=%d after=%d", registrationPort, current.GetPort())
	}
	currentBusinessPort := dynamicSkillBusinessPort(t, current.GetMetadata())
	if currentBusinessPort != businessPort {
		t.Fatalf("business port changed after Skill mount: before=%d after=%d", businessPort, currentBusinessPort)
	}
	t.Logf("dynamic Skill effective on same instance: instance=%s registrationPort=%d businessPort=%d",
		instanceID, registrationPort, currentBusinessPort)
	harness.KeepIfRequested(t)
}

func waitHealthyDynamicSkillInstance(
	t *testing.T,
	ctx context.Context,
	cfg *harness.Config,
	consumer api.ConsumerAPI,
	service string,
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

func dynamicMountedSkill(service *model.AgentService, skillID string) *model.AgentSkill {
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

func dynamicMountedSkillCount(service *model.AgentService) int {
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

func dynamicSkillBusinessPort(t *testing.T, metadata map[string]string) int {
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
