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
			} else {
				require.Equal(t, "http://127.0.0.1:9091", prom.Address)
				require.Equal(t, 10*time.Second, prom.Interval)
			}
		})
	}
}
