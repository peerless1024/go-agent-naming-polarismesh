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
	"testing"
	"time"

	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	polarisprom "github.com/polarismesh/polaris-go/plugin/metrics/prometheus"
	"github.com/stretchr/testify/require"
)

func TestMonitoringExampleConfigs(t *testing.T) {
	t.Setenv("POLARIS_SERVER", "127.0.0.1")
	t.Setenv("POLARIS_TOKEN", "")
	t.Setenv("POLARIS_PUSHGATEWAY_ADDRESS", "http://127.0.0.1:9091")
	for _, mode := range []string{"pull", "push"} {
		t.Run(mode, func(t *testing.T) {
			cfg, err := polarisconfig.LoadConfigurationByFile(mode + ".yaml")
			require.NoError(t, err)
			stats := cfg.GetGlobal().GetStatReporter()
			require.True(t, stats.IsEnable())
			require.Equal(t, []string{polarisprom.PluginName}, stats.GetChain())
			prom, ok := stats.GetPluginConfig(polarisprom.PluginName).(*polarisprom.Config)
			require.True(t, ok)
			require.Equal(t, mode, prom.Type)
			require.Equal(t, 2, prom.ReportVersion)
			if mode == "pull" {
				require.Equal(t, "127.0.0.1", prom.IP)
				require.Equal(t, "28081", prom.PortStr)
				require.Equal(t, 15*time.Second, prom.Interval)
				require.False(t, prom.PushGatewayBatchSemantics)
			} else {
				require.Equal(t, "http://127.0.0.1:9091", prom.Address)
				require.Equal(t, 10*time.Second, prom.Interval)
				require.True(t, prom.PushGatewayBatchSemantics)
			}
		})
	}
}

func TestLoadSDKConfigDefaultsToPull(t *testing.T) {
	t.Setenv("POLARIS_TOKEN", "")
	cfg, prom, err := loadSDKConfig(options{
		reportMode:  "pull",
		server:      "127.0.0.1",
		polarisPort: 8091,
		metricsPort: 28082,
		timeout:     5 * time.Second,
	})
	require.NoError(t, err)
	require.Equal(t, "pull", prom.Type)
	require.Equal(t, "127.0.0.1", prom.IP)
	require.Equal(t, "28082", prom.PortStr)
	require.Equal(t, 15*time.Second, prom.Interval)
	require.Equal(t, 2, prom.ReportVersion)
	stats := cfg.GetGlobal().GetStatReporter()
	require.True(t, stats.IsEnable())
	require.Equal(t, []string{polarisprom.PluginName}, stats.GetChain())
	require.Equal(t, []string{"127.0.0.1:8091"},
		cfg.GetGlobal().GetServerConnector().GetAddresses())
}

func TestLoadSDKConfigPushMode(t *testing.T) {
	cfg, prom, err := loadSDKConfig(options{
		reportMode:         "push",
		server:             "127.0.0.1",
		polarisPort:        8091,
		pushgatewayAddress: "http://127.0.0.1:9091",
		timeout:            5 * time.Second,
	})
	require.NoError(t, err)
	require.Equal(t, "push", prom.Type)
	require.Equal(t, "http://127.0.0.1:9091", prom.Address)
	require.Equal(t, 10*time.Second, prom.Interval)
	require.Equal(t, 2, prom.ReportVersion)
	require.True(t, prom.PushGatewayBatchSemantics)
	require.True(t, cfg.GetGlobal().GetStatReporter().IsEnable())
}

func TestLoadSDKConfigRejectsInvalidOptions(t *testing.T) {
	t.Setenv("POLARIS_PUSHGATEWAY_ADDRESS", "")
	_, _, err := loadSDKConfig(options{
		reportMode: "push", server: "127.0.0.1", polarisPort: 8091,
	})
	require.ErrorContains(t, err, "push mode requires")

	_, _, err = loadSDKConfig(options{
		reportMode: "stream", server: "127.0.0.1", polarisPort: 8091,
	})
	require.ErrorContains(t, err, "unsupported -mode")

	_, _, err = loadSDKConfig(options{reportMode: "pull", polarisPort: 8091})
	require.ErrorContains(t, err, "set -server")

	_, _, err = loadSDKConfig(options{
		reportMode: "pull", server: "127.0.0.1", polarisPort: 8091, metricsPort: 0,
	})
	require.ErrorContains(t, err, "metrics port")
}

func TestConfigFileOverridesMode(t *testing.T) {
	t.Setenv("POLARIS_SERVER", "127.0.0.1")
	t.Setenv("POLARIS_TOKEN", "")
	t.Setenv("POLARIS_PUSHGATEWAY_ADDRESS", "http://127.0.0.1:9091")
	cfg, prom, err := loadSDKConfig(options{
		configPath: "push.yaml",
		reportMode: "pull",
		timeout:    5 * time.Second,
	})
	require.NoError(t, err)
	require.Equal(t, "push", prom.Type)
	require.Equal(t, "http://127.0.0.1:9091", prom.Address)
	require.True(t, prom.PushGatewayBatchSemantics)
	require.True(t, cfg.GetGlobal().GetStatReporter().IsEnable())
}

func TestValidateReporterRequiresBatchSemanticsForPush(t *testing.T) {
	require.ErrorContains(t, validateReporter(&polarisprom.Config{
		Type: "push", Address: "http://127.0.0.1:9091", ReportVersion: 2,
	}), "pushGatewayBatchSemantics=true")
}

func TestIsChatMode(t *testing.T) {
	require.False(t, isChatMode(options{}))
	require.False(t, isChatMode(options{triggerAddr: "127.0.0.1:18080"}))
	require.True(t, isChatMode(options{question: "What is the weather in Shenzhen?"}))
	require.True(t, isChatMode(options{interactive: true}))
	require.True(t, isChatMode(options{chatAddr: "127.0.0.1:18081"}))
}
