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
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	polarisprom "github.com/polarismesh/polaris-go/plugin/metrics/prometheus"
)

func isChatMode(opts options) bool {
	return opts.question != "" || opts.interactive || opts.chatAddr != ""
}

// loadSDKConfig loads the YAML configuration given by -config, or builds the
// default v2 Pull or Push monitoring configuration for -mode.
func loadSDKConfig(opts options) (polarisconfig.Configuration, *polarisprom.Config, error) {
	if opts.configPath != "" {
		cfg, err := polarisconfig.LoadConfigurationByFile(opts.configPath)
		if err != nil {
			return nil, nil, fmt.Errorf("load Polaris configuration: %w", err)
		}
		reporter := cfg.GetGlobal().GetStatReporter()
		prom, ok := reporter.GetPluginConfig(polarisprom.PluginName).(*polarisprom.Config)
		if !reporter.IsEnable() || !ok {
			return nil, nil, errors.New("enable global.statReporter with the prometheus plugin")
		}
		cfg.GetGlobal().GetAPI().SetTimeout(opts.timeout)
		cfg.GetConsumer().GetLocalCache().SetPersistEnable(false)
		return cfg, prom, nil
	}

	server := strings.TrimSpace(opts.server)
	if server == "" {
		return nil, nil, errors.New("set -server, POLARIS_SERVER, or -config")
	}
	cfg := polarisconfig.NewDefaultConfiguration(
		[]string{net.JoinHostPort(server, strconv.Itoa(opts.polarisPort))},
	)
	cfg.GetGlobal().GetAPI().SetTimeout(opts.timeout)
	cfg.GetGlobal().GetAPI().SetMaxRetryTimes(0)
	cfg.GetGlobal().GetAdmin().SetPort(0)
	cfg.GetConsumer().GetLocalCache().SetPersistEnable(false)
	if token := os.Getenv("POLARIS_TOKEN"); token != "" {
		cfg.GetGlobal().GetServerConnector().SetToken(token)
	}

	var prom *polarisprom.Config
	switch strings.ToLower(strings.TrimSpace(opts.reportMode)) {
	case "pull":
		if opts.metricsPort <= 0 || opts.metricsPort > 65535 {
			return nil, nil, fmt.Errorf("metrics port %d is out of range", opts.metricsPort)
		}
		prom = &polarisprom.Config{
			Type:          "pull",
			IP:            "127.0.0.1",
			PortStr:       strconv.Itoa(opts.metricsPort),
			Interval:      15 * time.Second,
			ReportVersion: 2,
		}
	case "push":
		address := strings.TrimSpace(opts.pushgatewayAddress)
		if address == "" {
			return nil, nil, errors.New("push mode requires -pushgateway-address or POLARIS_PUSHGATEWAY_ADDRESS")
		}
		prom = &polarisprom.Config{
			Type:                      "push",
			Address:                   address,
			Interval:                  10 * time.Second,
			ReportVersion:             2,
			PushGatewayBatchSemantics: true,
		}
	default:
		return nil, nil, fmt.Errorf("unsupported -mode %q: use pull or push", opts.reportMode)
	}
	stats := cfg.GetGlobal().GetStatReporter()
	stats.SetEnable(true)
	stats.SetChain([]string{polarisprom.PluginName})
	if err := stats.SetPluginConfig(polarisprom.PluginName, prom); err != nil {
		return nil, nil, fmt.Errorf("configure prometheus stat reporter: %w", err)
	}
	return cfg, prom, nil
}

func validateReporter(prom *polarisprom.Config) error {
	if prom == nil {
		return errors.New("prometheus stat reporter configuration is missing")
	}
	if prom.ReportVersion != 2 {
		return errors.New("set the prometheus reportVersion to 2")
	}
	switch prom.Type {
	case "pull":
		return nil
	case "push":
		if strings.TrimSpace(prom.Address) == "" {
			return errors.New("set POLARIS_PUSHGATEWAY_ADDRESS to the Pushgateway origin")
		}
		if !prom.PushGatewayBatchSemantics {
			return errors.New("push mode requires a Polaris Pushgateway with pushGatewayBatchSemantics=true")
		}
		return nil
	default:
		return fmt.Errorf("unsupported monitoring mode %q", prom.Type)
	}
}

func logPullTarget(prom *polarisprom.Config) {
	if prom.Type == "pull" {
		log.Printf("Pull v2: scrape http://%s:%s/metrics after the first %s collection interval; upstream_rq_timeout is total duration",
			prom.IP, prom.PortStr, prom.Interval)
	}
}

func logPushContext(sdk api.SDKContext, prom *polarisprom.Config) {
	if prom.Type == "push" {
		log.Printf("Push v2: check MCP and Agent PUTs under /metrics/job/polaris-client/callee_instance_type/{mcp,agent}; SDK context=%s",
			sdk.GetValueContext().GetClientId())
	}
}
