/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
	}{
		{name: "valid", mutate: func(*Config) {}},
		{name: "missing namespace", mutate: func(c *Config) { c.Namespace = "" }, wantErr: true},
		{name: "missing service", mutate: func(c *Config) { c.ServiceName = "" }, wantErr: true},
		{name: "agent mismatch", mutate: func(c *Config) { c.AgentName = "other" }, wantErr: true},
		{name: "invalid port", mutate: func(c *Config) { c.AdvertisePort = 65536 }, wantErr: true},
		{name: "invalid path", mutate: func(c *Config) { c.A2APath = "a2a" }, wantErr: true},
		{name: "parent path", mutate: func(c *Config) { c.A2APath = "/a2a/../admin" }, wantErr: true},
		{name: "encoded parent path", mutate: func(c *Config) { c.A2APath = "/a2a/%2e%2e/admin" }, wantErr: true},
		{name: "dot path", mutate: func(c *Config) { c.A2APath = "/a2a/./rpc" }, wantErr: true},
		{name: "empty path segment", mutate: func(c *Config) { c.A2APath = "/a2a//rpc" }, wantErr: true},
		{name: "mux wildcard", mutate: func(c *Config) { c.A2APath = "/a2a/{id}/{id}" }, wantErr: true},
		{name: "encoded path", mutate: func(c *Config) { c.A2APath = "/a2a/%20" }, wantErr: true},
		{name: "negative timeout", mutate: func(c *Config) { c.PolarisRequestTimeout = -1 }, wantErr: true},
		{name: "unsupported transport", mutate: func(c *Config) { c.Transport = "GRPC" }, wantErr: true},
		{name: "unsupported scheme", mutate: func(c *Config) { c.Scheme = "ftp" }, wantErr: true},
		{name: "invalid registration port", mutate: func(c *Config) { c.RegistrationPort = 0 }, wantErr: true},
		{name: "unsupported a2a version", mutate: func(c *Config) { c.A2AVersion = "2.0" }, wantErr: true},
		{name: "invalid registry ttl", mutate: func(c *Config) { c.RegistryTTL = 0 }, wantErr: true},
		{name: "invalid skill mode", mutate: func(c *Config) { c.SkillMode = "unknown" }, wantErr: true},
		{name: "invalid skill list limit", mutate: func(c *Config) { c.SkillListLimit = 1001 }, wantErr: true},
		{name: "invalid skill max", mutate: func(c *Config) { c.SkillMaxSkills = 0 }, wantErr: true},
		{name: "skill without version", mutate: func(c *Config) {
			c.SkillRefs = []SkillRef{{Namespace: "Production", Name: "demo"}}
		}, wantErr: true},
		{name: "auto discovery other namespace", mutate: func(c *Config) {
			c.AutoDiscovery.Namespaces = []string{"Development"}
		}, wantErr: true},
		{name: "auto discovery empty namespace", mutate: func(c *Config) {
			c.AutoDiscovery.Namespaces = []string{" "}
		}, wantErr: true},
		{name: "auto discovery too many candidates", mutate: func(c *Config) {
			c.AutoDiscovery.MaxCandidates = 11
		}, wantErr: true},
		{name: "auto discovery too many hops", mutate: func(c *Config) {
			c.AutoDiscovery.MaxHops = 6
		}, wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := providerConfig()
			test.mutate(&config)
			err := config.Validate()
			if test.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestSkillRefValidate(t *testing.T) {
	require.NoError(t, SkillRef{Namespace: "Production", Name: "weather", Version: "1.0.0"}.Validate())
	require.Error(t, SkillRef{Namespace: "Production", Name: "weather"}.Validate())
	require.Error(t, SkillRef{Namespace: "Production", Name: "weather", Version: "1/2"}.Validate())
}

func TestConfigNormalizeDoesNotMutateOriginalSlice(t *testing.T) {
	config := providerConfig()
	config.SkillRefs = []SkillRef{{Namespace: " Production ", Name: " weather ", Version: " 1.0.0 "}}
	normalized := config.Normalize()
	require.Equal(t, " Production ", config.SkillRefs[0].Namespace)
	require.Equal(t, "Production", normalized.SkillRefs[0].Namespace)
}

func TestConfigNormalizePreservesLegacyServiceSkillMerge(t *testing.T) {
	config := providerConfig()
	config.UseServiceSkills = true
	config.SkillMode = ""
	config.SkillRefs = []SkillRef{{Namespace: "Production", Name: "explicit", Version: "1.0.0"}}
	normalized := config.Normalize()
	require.Equal(t, SkillModeMounted, normalized.SkillMode)

	config.SkillMode = SkillModeNames
	require.Equal(t, SkillModeNames, config.Normalize().SkillMode)
}

func TestAutoDiscoveryDefaultsAndNormalization(t *testing.T) {
	defaults := DefaultConfig()
	require.False(t, defaults.AutoDiscovery.Enabled)
	require.Empty(t, defaults.AutoDiscovery.Namespaces)
	require.Equal(t, 10, defaults.AutoDiscovery.MaxCandidates)
	require.Equal(t, 3, defaults.AutoDiscovery.MaxHops)

	config := Config{
		Namespace:        "Production",
		ServiceName:      "customer-agent",
		RegistrationPort: 1,
		AutoDiscovery: AutoDiscoveryConfig{
			Namespaces: []string{" Production ", "Production"},
		},
	}
	normalized := config.Normalize()
	require.Equal(t, []string{"Production"}, normalized.AutoDiscovery.Namespaces)
	require.Equal(t, 10, normalized.AutoDiscovery.MaxCandidates)
	require.Equal(t, 3, normalized.AutoDiscovery.MaxHops)
	require.Equal(t, []string{" Production ", "Production"}, config.AutoDiscovery.Namespaces)
	require.NoError(t, normalized.Validate())
}

func TestAutoDiscoveryAcceptsCurrentNamespace(t *testing.T) {
	config := providerConfig()
	config.AutoDiscovery.Enabled = true
	config.AutoDiscovery.Namespaces = []string{"Production"}
	require.NoError(t, config.Validate())

	config = providerConfig()
	config.AutoDiscovery = AutoDiscoveryConfig{}
	require.NoError(t, config.Validate())
}

func providerConfig() Config {
	config := DefaultConfig()
	config.Namespace = "Production"
	config.ServiceName = "customer-agent"
	config.AgentName = "customer-agent"
	config.AgentVersion = "1.2.3"
	config.AdvertiseHost = "127.0.0.1"
	config.AdvertisePort = 18080
	config.A2APath = "/a2a"
	config.Transport = "JSONRPC"
	return config
}
