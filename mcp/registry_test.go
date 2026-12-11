/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	"github.com/polarismesh/polaris-go/pkg/model"
	polarissdk "github.com/polarismesh/polaris-go/pkg/sdk"
	"github.com/stretchr/testify/require"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
	polarisregistry "trpc.group/trpc-go/trpc-naming-polarismesh/registry"
)

func TestWrapRegistryStartup(t *testing.T) {
	registerErr := errors.New("register failed")
	reportErr := errors.New("report failed")
	cleanupErr := errors.New("rollback failed")
	tests := []struct {
		name              string
		policy            string
		transport         Transport
		disabled          bool
		heartbeatOnly     bool
		stdio             bool
		empty             bool
		cancelled         bool
		badResponse       bool
		cancelOnList      bool
		terminateErr      bool
		registerErr       error
		reportErr         error
		deregisterErr     error
		wantReport        bool
		wantCollect       bool
		wantRollback      bool
		wantTerminate     bool
		wantErr           error
		wantErrorContains string
		legacySDK         bool
	}{
		{name: "reports once", wantCollect: true, wantReport: true},
		{name: "reports through a stateful session", transport: TransportStreamableHTTP,
			wantCollect: true, wantReport: true, wantTerminate: true},
		{name: "reports through legacy SSE", transport: TransportSSE, wantCollect: true, wantReport: true},
		{name: "SDK switch is off", disabled: true},
		{name: "warn with SDK pending release", legacySDK: true, policy: ContractReportWarn},
		{name: "fail fast with SDK pending release", legacySDK: true,
			wantErrorContains: "ListToolsRaw support"},
		{name: "heartbeat only", heartbeatOnly: true},
		{name: "stdio", stdio: true, heartbeatOnly: true},
		{name: "registration fails", policy: ContractReportWarn, registerErr: registerErr, wantErr: registerErr},
		{name: "empty directory", empty: true, wantCollect: true},
		{name: "cancelled before collect", cancelled: true, wantRollback: true, wantErr: context.Canceled},
		{name: "session cleaned up after cancellation", transport: TransportStreamableHTTP, cancelOnList: true,
			wantCollect: true, wantRollback: true, wantTerminate: true, wantErrorContains: "list MCP tools"},
		{name: "returns collection and rollback errors when session termination also fails", transport: TransportStreamableHTTP,
			cancelOnList: true, terminateErr: true, deregisterErr: cleanupErr, wantCollect: true, wantRollback: true,
			wantTerminate: true, wantErrorContains: "list MCP tools"},
		{name: "warn on bad response", policy: ContractReportWarn, badResponse: true, wantCollect: true},
		{name: "fail fast on bad response", badResponse: true, wantCollect: true, wantRollback: true,
			wantErrorContains: "list MCP tools"},
		{name: "warn on report failure", policy: ContractReportWarn, reportErr: reportErr,
			wantCollect: true, wantReport: true},
		{name: "fail fast on report failure", reportErr: reportErr,
			wantCollect: true, wantReport: true, wantRollback: true, wantErr: reportErr},
		{name: "returns report and rollback errors", reportErr: reportErr, deregisterErr: cleanupErr,
			wantCollect: true, wantReport: true, wantRollback: true, wantErr: reportErr},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.legacySDK && sdkSupportsRawTools() {
				t.Skip("requires the published SDK without ListToolsRaw")
			}
			if !test.legacySDK && (test.wantCollect || test.cancelled) && !sdkSupportsRawTools() {
				t.Skip("requires the SDK with ListToolsRaw")
			}
			cfg := testConfig()
			cfg.ContractReportPolicy = test.policy
			cfg.EndpointPath = "/external/mcp"
			cfg.Timeout = time.Second
			if test.transport == TransportSSE {
				cfg.Transport = TransportSSE
				cfg.ProtocolVersion = trpcmcp.ProtocolVersion_2024_11_05
			}
			registryConfig := &polarisregistry.Config{
				Namespace: cfg.Namespace, ServiceName: cfg.Service, EnableRegister: true, DisableHealthCheck: true,
			}
			registryConfig, err := PrepareRegistryConfig(*registryConfig, cfg)
			require.NoError(t, err)
			if test.heartbeatOnly {
				registryConfig.EnableRegister = false
			}
			if test.disabled {
				registryConfig.BindAddress = registryConfig.Endpoints[0].Address
				registryConfig.Endpoints = nil
			}
			if test.stdio {
				cfg.Transport, cfg.Host, cfg.Port, cfg.EndpointPath = TransportStdio, "", 0, ""
			}
			prepared, err := PrepareServer(context.Background(), cfg)
			require.NoError(t, err)
			provider := newContractRegistryProvider(!test.disabled)
			provider.registerErr, provider.reportErr, provider.deregisterErr = test.registerErr, test.reportErr, test.deregisterErr
			base, err := polarisregistry.NewRegistry(provider, registryConfig)
			require.NoError(t, err)

			localPath := "/internal/mcp"
			var handler http.Handler
			if cfg.Transport == TransportSSE {
				server := trpcmcp.NewSSEServer(cfg.Service, cfg.ServerVersion, trpcmcp.WithBasePath("/internal"))
				server.RegisterTool(trpcmcp.NewTool("sample"), func(context.Context, *trpcmcp.CallToolRequest) (*trpcmcp.CallToolResult, error) {
					return trpcmcp.NewTextResult("sample"), nil
				})
				handler = server
				localPath = "/internal/sse"
			} else {
				server := trpcmcp.NewServer(cfg.Service, cfg.ServerVersion, trpcmcp.WithServerPath(localPath),
					trpcmcp.WithStatelessMode(!test.wantTerminate), trpcmcp.WithPostSSEEnabled(false))
				if !test.empty {
					server.RegisterTool(trpcmcp.NewTool("sample"), nil)
				}
				handler = server.Handler()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
			defer cancel()
			var requests atomic.Int32
			var terminated atomic.Int32
			var requestedBeforeRegister atomic.Bool
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sequence := requests.Add(1)
				if r.Method != http.MethodDelete && !provider.registered.Load() {
					requestedBeforeRegister.Store(true)
				}
				if r.Method == http.MethodDelete {
					terminated.Add(1)
					if test.terminateErr {
						http.Error(w, "cannot terminate session", http.StatusInternalServerError)
						return
					}
				}
				if test.cancelOnList && sequence == 3 {
					cancel()
					return
				}
				if test.badResponse && sequence > 2 {
					http.Error(w, "catalog unavailable", http.StatusServiceUnavailable)
					return
				}
				handler.ServeHTTP(w, r)
			}))
			t.Cleanup(httpServer.Close)

			if test.cancelled {
				cancel()
			}
			localEndpoint := httpServer.URL + localPath
			if test.disabled {
				localEndpoint = ""
			}
			registry, err := prepared.WrapRegistry(ctx, base, localEndpoint)
			require.NoError(t, err)
			t.Cleanup(func() {
				provider.deregisterErr = nil
				require.NoError(t, registry.Deregister(cfg.Service))
			})
			err = registry.Register(cfg.Service)
			switch {
			case test.wantErr != nil:
				require.ErrorIs(t, err, test.wantErr)
			case test.wantErrorContains != "":
				require.ErrorContains(t, err, test.wantErrorContains)
			default:
				require.NoError(t, err)
			}
			if test.deregisterErr != nil {
				require.ErrorContains(t, err, cleanupErr.Error())
			}
			require.Equal(t, test.wantCollect, requests.Load() > 0)
			if test.wantTerminate {
				require.Eventually(t, func() bool { return terminated.Load() == 1 }, time.Second, time.Millisecond)
			} else {
				require.Zero(t, terminated.Load())
			}
			require.False(t, requestedBeforeRegister.Load())
			if test.legacySDK && test.policy != ContractReportWarn {
				require.Zero(t, provider.registers)
				require.Zero(t, provider.deregisters)
			} else if !test.heartbeatOnly {
				require.Equal(t, 1, provider.registers)
			}
			require.Equal(t, test.wantReport, len(provider.reports) > 0)
			require.Equal(t, test.wantRollback, provider.deregisters > 0)
			if test.deregisterErr != nil {
				require.True(t, provider.registered.Load())
				provider.deregisterErr = nil
				require.NoError(t, registry.Deregister(cfg.Service))
				require.False(t, provider.registered.Load())
			}
			if test.wantReport {
				require.Len(t, provider.reports, 1)
				contract := provider.reports[0]
				require.Equal(t, cfg.Namespace, contract.Namespace)
				require.Equal(t, cfg.Service, contract.Service)
				require.Equal(t, "mcp", contract.Type)
				require.Contains(t, contract.Content, "/external/mcp")
				require.Less(t, *contract.Timeout, 800*time.Millisecond)
				require.Positive(t, *contract.Timeout)
				require.Zero(t, *contract.RetryCount)
				if test.reportErr == nil {
					require.ErrorContains(t, registry.Register(cfg.Service), "already has registered instances")
					require.Len(t, provider.reports, 1)
				}
			}
		})
	}
}

func TestWrapRegistryValidatesFinalRegistration(t *testing.T) {
	for _, test := range []struct {
		name     string
		snapshot polarisregistry.RegistrationSnapshot
		wantErr  string
	}{
		{name: "address", snapshot: polarisregistry.RegistrationSnapshot{Host: "127.0.0.2"},
			wantErr: "MCP registration request does not match"},
		{name: "port", snapshot: polarisregistry.RegistrationSnapshot{RegistrationPort: 19090},
			wantErr: "MCP registration request does not match"},
		{name: "transport", snapshot: polarisregistry.RegistrationSnapshot{Protocol: string(TransportSSE)},
			wantErr: "MCP registration request does not match"},
		{name: "empty transport", snapshot: polarisregistry.RegistrationSnapshot{SetProtocol: true},
			wantErr: "MCP registration request does not match"},
		{name: "version", snapshot: polarisregistry.RegistrationSnapshot{Version: "2.0.0"},
			wantErr: "MCP registration request does not match"},
		{name: "path", snapshot: polarisregistry.RegistrationSnapshot{
			Metadata: map[string]string{model.MCPMetadataKeyEndpointPath: "/other"}},
			wantErr: "MCP registration request metadata"},
		{name: "compatible metadata", snapshot: polarisregistry.RegistrationSnapshot{
			Metadata: map[string]string{"deployment": "green"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.ContractReportPolicy = ContractReportWarn
			prepared, err := PrepareServer(context.Background(), cfg)
			require.NoError(t, err)
			registryConfig, err := PrepareRegistryConfig(polarisregistry.Config{
				Namespace: cfg.Namespace, ServiceName: cfg.Service, EnableRegister: true, DisableHealthCheck: true,
				InstanceID: "explicit-id",
			}, cfg)
			require.NoError(t, err)
			provider := newContractRegistryProvider(true)
			base, err := polarisregistry.NewRegistry(provider, registryConfig)
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			registry, err := prepared.WrapRegistry(ctx, base, "http://127.0.0.1:9000/local")
			require.NoError(t, err)

			snapshotReads := 0
			snapshot := test.snapshot
			require.NoError(t, polarisregistry.RegisterMetadataProvider(cfg.Service,
				polarisregistry.RegistrationSnapshotProviderFunc(func() (polarisregistry.RegistrationSnapshot, error) {
					snapshotReads++
					return snapshot, nil
				})))
			t.Cleanup(func() { polarisregistry.UnregisterMetadataProvider(cfg.Service) })
			t.Cleanup(func() { require.NoError(t, registry.Deregister(cfg.Service)) })
			if test.wantErr != "" {
				require.ErrorContains(t, registry.Register(cfg.Service), test.wantErr)
				require.Zero(t, provider.registers)
				require.Zero(t, provider.deregisters, "local validation must not deregister an existing ID")
				require.Empty(t, provider.reports)
				require.Equal(t, 1, snapshotReads)
				// The same registry can register when the provider fixes its next snapshot.
				snapshot = polarisregistry.RegistrationSnapshot{}
			}
			require.NoError(t, registry.Register(cfg.Service))
			require.Equal(t, 1, provider.registers)
			if test.wantErr == "" {
				require.Equal(t, "green", provider.lastRegistration.Metadata["deployment"])
				require.Equal(t, 1, snapshotReads)
			}
			require.NoError(t, registry.Deregister(cfg.Service))
			require.Equal(t, 1, provider.deregisters)
		})
	}
}

func TestWrapRegistryValidatesStaticEndpoint(t *testing.T) {
	cfg := testConfig()
	prepared, err := PrepareServer(context.Background(), cfg)
	require.NoError(t, err)
	for _, test := range []struct {
		name   string
		mutate func(*polarisregistry.Config)
	}{
		{name: "namespace", mutate: func(c *polarisregistry.Config) { c.Namespace = "other" }},
		{name: "service", mutate: func(c *polarisregistry.Config) { c.ServiceName = "other" }},
		{name: "transport", mutate: func(c *polarisregistry.Config) { c.Endpoints[0].Protocol = string(TransportSSE) }},
		{name: "version", mutate: func(c *polarisregistry.Config) { c.Endpoints[0].Version = "2.0.0" }},
		{name: "path", mutate: func(c *polarisregistry.Config) {
			c.Endpoints[0].Metadata[model.MCPMetadataKeyEndpointPath] = "/other"
		}},
		{name: "address", mutate: func(c *polarisregistry.Config) { c.Endpoints[0].Address = "127.0.0.1:19090" }},
		{name: "dynamic mode", mutate: func(c *polarisregistry.Config) { c.Endpoints = nil }},
	} {
		t.Run(test.name, func(t *testing.T) {
			registryConfig, err := PrepareRegistryConfig(polarisregistry.Config{
				Namespace: cfg.Namespace, ServiceName: cfg.Service, EnableRegister: true, DisableHealthCheck: true,
			}, cfg)
			require.NoError(t, err)
			test.mutate(registryConfig)
			base, err := polarisregistry.NewRegistry(newContractRegistryProvider(true), registryConfig)
			require.NoError(t, err)
			_, err = prepared.WrapRegistry(context.Background(), base, "http://127.0.0.1:9000/local")
			require.Error(t, err)
		})
	}
}

func TestWrapRegistryRejectsReusingBase(t *testing.T) {
	cfg := testConfig()
	prepared, err := PrepareServer(context.Background(), cfg)
	require.NoError(t, err)
	registryConfig, err := PrepareRegistryConfig(polarisregistry.Config{
		Namespace: cfg.Namespace, ServiceName: cfg.Service, EnableRegister: true, DisableHealthCheck: true,
	}, cfg)
	require.NoError(t, err)
	provider := newContractRegistryProvider(true)
	base, err := polarisregistry.NewRegistry(provider, registryConfig)
	require.NoError(t, err)

	_, err = prepared.WrapRegistry(context.Background(), base, prepared.Endpoint)
	require.NoError(t, err)
	validator, ok := base.Provider.(*contractRegistrationProvider)
	require.True(t, ok)
	require.Same(t, provider, validator.ProviderAPI)

	_, err = prepared.WrapRegistry(context.Background(), base, prepared.Endpoint)
	require.ErrorContains(t, err, "already has an MCP contract wrapper")
	require.Same(t, validator, base.Provider)
}

type contractRegistryProvider struct {
	api.ProviderAPI
	sdk              api.SDKContext
	registered       atomic.Bool
	reports          []*model.ServiceContract
	lastRegistration *api.InstanceRegisterRequest
	registers        int
	deregisters      int
	registerErr      error
	reportErr        error
	deregisterErr    error
}

func newContractRegistryProvider(enabled bool) *contractRegistryProvider {
	cfg := polarisconfig.NewDefaultConfiguration(nil)
	cfg.GetProvider().SetReportServiceContractEnable(enabled)
	return &contractRegistryProvider{sdk: contractRegistrySDK{cfg: cfg}}
}

func (p *contractRegistryProvider) SDKContext() api.SDKContext { return p.sdk }

func (p *contractRegistryProvider) Register(req *api.InstanceRegisterRequest) (*model.InstanceRegisterResponse, error) {
	p.registers++
	p.lastRegistration = req
	if p.registerErr != nil {
		return nil, p.registerErr
	}
	p.registered.Store(true)
	id := req.InstanceId
	if id == "" {
		id = "mcp-1"
	}
	return &model.InstanceRegisterResponse{InstanceID: id}, nil
}

func (p *contractRegistryProvider) ReportServiceContract(req *api.ReportServiceContractRequest) (*model.ReportServiceContractResponse, error) {
	p.reports = append(p.reports, req.ServiceContract)
	return &model.ReportServiceContractResponse{}, p.reportErr
}

func (p *contractRegistryProvider) Deregister(*api.InstanceDeRegisterRequest) error {
	p.deregisters++
	if p.deregisterErr != nil {
		return p.deregisterErr
	}
	p.registered.Store(false)
	return nil
}

type contractRegistrySDK struct {
	api.SDKContext
	cfg polarisconfig.Configuration
}

func (s contractRegistrySDK) GetConfig() polarisconfig.Configuration { return s.cfg }

func (s contractRegistrySDK) GetValueContext() polarissdk.ValueContext { return nil }

func TestWrapRegistrySessionCleanupHonorsStartupBudget(t *testing.T) {
	if !sdkSupportsRawTools() {
		t.Skip("requires the SDK with ListToolsRaw")
	}

	for _, phase := range []string{trpcmcp.MethodNotificationsInitialized, trpcmcp.MethodToolsList} {
		for _, policy := range []string{ContractReportWarn, ContractReportFailFast} {
			t.Run(phase+"/"+policy, func(t *testing.T) {
				const budget = 150 * time.Millisecond
				type authKey struct{}
				ctx := context.WithValue(context.Background(), authKey{}, "catalog-token")
				deletes := make(chan string, 2)
				releaseDelete := make(chan struct{})
				var releaseOnce sync.Once
				release := func() { releaseOnce.Do(func() { close(releaseDelete) }) }

				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodDelete {
						deletes <- r.Header.Get("Mcp-Session-Id") + "/" + r.Header.Get("Authorization")
						select {
						case <-releaseDelete:
							w.WriteHeader(http.StatusNoContent)
						case <-r.Context().Done():
						}
						return
					}
					var call struct {
						Method string
						ID     json.RawMessage
					}
					if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
						http.Error(w, "invalid JSON-RPC request", http.StatusBadRequest)
						return
					}
					switch call.Method {
					case phase:
						<-r.Context().Done()
					case trpcmcp.MethodInitialize:
						w.Header().Set("Content-Type", "application/json")
						w.Header().Set("Mcp-Session-Id", "collection-session")
						_ = json.NewEncoder(w).Encode(trpcmcp.JSONRPCResponse{
							JSONRPC: "2.0", ID: call.ID,
							Result: trpcmcp.InitializeResult{
								ProtocolVersion: trpcmcp.ProtocolVersion_2025_03_26,
								Capabilities:    trpcmcp.ServerCapabilities{Tools: &trpcmcp.ToolsCapability{}},
								ServerInfo:      trpcmcp.Implementation{Name: "test", Version: "1"},
							},
						})
					case trpcmcp.MethodNotificationsInitialized:
						w.WriteHeader(http.StatusAccepted)
					default:
						http.Error(w, "unexpected method", http.StatusBadRequest)
					}
				}))
				t.Cleanup(server.Close)
				t.Cleanup(release)

				cfg := testConfig()
				cfg.Timeout = budget
				cfg.ContractReportPolicy = policy
				cfg.ClientOptions = []trpcmcp.ClientOption{trpcmcp.WithHTTPBeforeRequest(
					func(ctx context.Context, req *http.Request) error {
						if token, ok := ctx.Value(authKey{}).(string); ok {
							req.Header.Set("Authorization", "Bearer "+token)
						}
						return nil
					},
				)}
				prepared, err := PrepareServer(ctx, cfg)
				require.NoError(t, err)
				provider := newContractRegistryProvider(true)
				regcfg, err := PrepareRegistryConfig(polarisregistry.Config{
					Namespace: cfg.Namespace, ServiceName: cfg.Service, EnableRegister: true, DisableHealthCheck: true,
				}, cfg)
				require.NoError(t, err)
				base, err := polarisregistry.NewRegistry(provider, regcfg)
				require.NoError(t, err)
				registry, err := prepared.WrapRegistry(ctx, base, server.URL)
				require.NoError(t, err)
				t.Cleanup(func() { _ = registry.Deregister(cfg.Service) })

				start := time.Now()
				err = registry.Register(cfg.Service)
				elapsed := time.Since(start)
				require.Less(t, elapsed, budget+100*time.Millisecond, "Register waited for DELETE")
				require.Empty(t, provider.reports)
				if policy == ContractReportWarn {
					require.NoError(t, err)
					require.Zero(t, provider.deregisters)
				} else {
					// On Go 1.21 the HTTP header deadline can return a net.Error
					// before the context deadline, without wrapping it.
					var timeoutErr net.Error
					require.ErrorAs(t, err, &timeoutErr)
					require.True(t, timeoutErr.Timeout(), "expected a startup timeout, got %v", err)
					require.Equal(t, 1, provider.deregisters)
				}
				select {
				case attempted := <-deletes:
					require.Equal(t, "collection-session/Bearer catalog-token", attempted)
				case <-time.After(time.Second):
					t.Fatal("DELETE was not attempted")
				}
				release()
			})
		}
	}
}
