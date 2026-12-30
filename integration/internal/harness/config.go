/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package harness contains shared real-Polaris fixtures for integration tests.
package harness

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	"github.com/polarismesh/polaris-go/pkg/model"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/localip"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/serviceadmin"
)

const (
	owner       = "trpc-agent-naming-polarismesh-e2e"
	ownerKey    = "examples.owner"
	runIDKey    = "examples.run.id"
	caseRootEnv = "POLARIS_E2E_CASE_ROOT"
)

// Config is the real Polaris endpoint and identity for one test process.
type Config struct {
	Server         string
	GRPCPort       int
	ConsolePort    int
	SkillPort      int
	Namespace      string
	RunID          string
	Token          string
	ConsoleToken   string
	SkillToken     string
	ServiceToken   string
	RequestTimeout time.Duration
	http           *http.Client
	runtimeDir     string
}

// Load reads the required Polaris environment, creates the shared namespace,
// and skips the test when POLARIS_SERVER is absent.
func Load(t *testing.T) *Config {
	t.Helper()
	server := strings.TrimSpace(os.Getenv("POLARIS_SERVER"))
	if server == "" {
		t.Skip("POLARIS_SERVER is required for real integration tests")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	cfg := &Config{
		Server:         server,
		GRPCPort:       envInt("POLARIS_GRPC_PORT", 8091),
		ConsolePort:    envInt("POLARIS_HTTP_PORT", 8090),
		SkillPort:      envInt("POLARIS_SKILL_GRPC_PORT", 8094),
		Namespace:      envString("POLARIS_E2E_NAMESPACE", "go-agent-naming-e2e"),
		RunID:          envString("POLARIS_E2E_RUN_ID", newRunID()),
		Token:          os.Getenv("POLARIS_TOKEN"),
		ConsoleToken:   firstEnv("POLARIS_CONSOLE_TOKEN", "POLARIS_TOKEN"),
		SkillToken:     firstEnv("POLARIS_SKILL_TOKEN", "POLARIS_TOKEN"),
		ServiceToken:   firstEnv("POLARIS_SERVICE_TOKEN", "POLARIS_TOKEN"),
		RequestTimeout: envDuration("POLARIS_E2E_TIMEOUT", 30*time.Second),
		http: &http.Client{
			Transport: transport,
			Timeout:   20 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	cfg.prepareCaseRuntime(t)
	if err := cfg.ensureNamespace(context.Background()); err != nil {
		t.Fatalf("ensure namespace %s: %v", cfg.Namespace, err)
	}
	t.Logf("Polaris integration run: server=%s namespace=%s run=%s",
		cfg.Server, cfg.Namespace, cfg.RunID)
	return cfg
}

func (c *Config) prepareCaseRuntime(t *testing.T) {
	t.Helper()
	root := strings.TrimSpace(os.Getenv(caseRootEnv))
	if root == "" {
		root = t.TempDir()
	}
	logDir := filepath.Join(root, "log")
	cacheDir := filepath.Join(root, "polaris", "backup")
	for _, dir := range []string{logDir, cacheDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create case runtime directory %s: %v", dir, err)
		}
	}
	if err := api.SetLoggersDir(logDir); err != nil {
		t.Fatalf("set Polaris SDK log directory %s: %v", logDir, err)
	}
	c.runtimeDir = root
	t.Logf("Polaris case runtime: root=%s log=%s cache=%s", root, logDir, cacheDir)
}

// DiscoverAddress returns the Polaris gRPC endpoint.
func (c *Config) DiscoverAddress() string {
	return fmt.Sprintf("%s:%d", c.Server, c.GRPCPort)
}

// ConsoleAddress returns the Polaris Console HTTP origin.
func (c *Config) ConsoleAddress() string {
	return fmt.Sprintf("http://%s:%d", c.Server, c.ConsolePort)
}

// SkillAddress returns the Polaris Skill gRPC endpoint.
func (c *Config) SkillAddress() string {
	return fmt.Sprintf("%s:%d", c.Server, c.SkillPort)
}

// LocalHost returns the local IP that reaches the Polaris server, so fixtures
// register a routable instance host instead of loopback.
func (c *Config) LocalHost(t *testing.T) string {
	t.Helper()
	host, err := localip.LocalHost(c.DiscoverAddress(), c.RequestTimeout)
	if err != nil {
		t.Fatalf("detect local host for %s: %v", c.DiscoverAddress(), err)
	}
	return host
}

// Unique returns a service or Skill name scoped to this run.
func (c *Config) Unique(prefix string) string {
	return fmt.Sprintf("gan-e2e-%s-%s", c.RunID, prefix)
}

// SDK creates one Polaris SDK context. Callers own and destroy it.
func (c *Config) SDK(enableSkill bool, options ...func(polarisconfig.Configuration)) (api.SDKContext, error) {
	cfg := polarisconfig.NewDefaultConfiguration([]string{c.DiscoverAddress()})
	cfg.GetGlobal().GetAPI().SetTimeout(c.RequestTimeout)
	cfg.GetGlobal().GetAPI().SetMaxRetryTimes(0)
	cfg.GetGlobal().GetServerConnector().SetConnectTimeout(c.RequestTimeout)
	cfg.GetGlobal().GetServerConnector().SetMessageTimeout(c.RequestTimeout)
	cfg.GetGlobal().GetAdmin().SetPort(0)
	cfg.GetGlobal().GetStatReporter().SetEnable(false)
	c.configureCaseRuntime(cfg)
	if c.Token != "" {
		cfg.GetGlobal().GetServerConnector().SetToken(c.Token)
	}
	if enableSkill {
		cfg.GetSkill().SetEnable(true)
		cfg.GetSkill().SetAddresses([]string{c.SkillAddress()})
		cfg.GetSkill().SetConnectTimeout(c.RequestTimeout)
		cfg.GetSkill().SetMessageTimeout(c.RequestTimeout)
		cfg.GetSkill().SetPersistEnable(false)
		cfg.GetSkill().SetFallbackToLocalCache(false)
		if c.SkillToken != "" {
			cfg.GetSkill().SetToken(c.SkillToken)
		}
	}
	for _, setup := range options {
		setup(cfg)
	}
	return api.InitContextByConfig(cfg)
}

func (c *Config) configureCaseRuntime(cfg polarisconfig.Configuration) {
	if c.runtimeDir == "" {
		return
	}
	localCache := cfg.GetConsumer().GetLocalCache()
	localCache.SetPersistEnable(true)
	localCache.SetPersistDir(filepath.Join(c.runtimeDir, "polaris", "backup"))
}

// Admin returns a Console service writer. The caller must close it.
func (c *Config) Admin() (*serviceadmin.Client, error) {
	timeout := c.RequestTimeout
	cfg := &serviceadmin.ServiceWriterConfigImpl{
		Addresses: []string{c.ConsoleAddress()},
		Token:     c.ConsoleToken,
		Timeout:   &timeout,
	}
	cfg.SetDefault()
	if err := cfg.Verify(); err != nil {
		return nil, err
	}
	return serviceadmin.New(cfg), nil
}

// EnsureService creates a service owned by this integration run.
func (c *Config) EnsureService(service string, serviceType model.ServiceType) error {
	admin, err := c.Admin()
	if err != nil {
		return err
	}
	defer admin.Close()
	metadata := map[string]string{
		ownerKey: owner,
		runIDKey: c.RunID,
	}
	_, err = admin.EnsureService(&serviceadmin.EnsureServiceRequest{
		ServiceWriteRequest: serviceadmin.ServiceWriteRequest{
			Namespace: c.Namespace,
			Service:   service,
			Type:      serviceType,
			Metadata:  &metadata,
		},
	})
	return err
}

// DeleteService removes one service owned by this run.
func (c *Config) DeleteService(service string, serviceType model.ServiceType) error {
	admin, err := c.Admin()
	if err != nil {
		return err
	}
	defer admin.Close()
	return admin.DeleteService(&serviceadmin.DeleteServiceRequest{
		Namespace: c.Namespace,
		Service:   service,
		Type:      &serviceType,
		Force:     true,
	})
}

// DeleteMCPContracts removes the exact contract keys created by an MCP fixture.
func (c *Config) DeleteMCPContracts(service, protocol string, versions ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), c.RequestTimeout)
	defer cancel()
	payload := make([]map[string]string, 0, len(versions))
	for _, version := range versions {
		payload = append(payload, map[string]string{
			"namespace": c.Namespace, "service": service, "type": "mcp", "protocol": protocol, "version": version,
		})
	}
	response, err := c.consoleJSON(ctx, http.MethodPost, "/naming/v1/service/contracts/delete", payload)
	if err != nil {
		return err
	}
	if response.Code != 200000 {
		return fmt.Errorf("delete MCP contracts code=%d info=%s", response.Code, response.Info)
	}
	return nil
}

// ReadConsoleData decodes the data field returned by a Console list API.
func (c *Config) ReadConsoleData(ctx context.Context, path string, query url.Values, output any) error {
	response, err := c.consoleJSON(ctx, http.MethodGet, path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	if response.Code != 200000 {
		return fmt.Errorf("console %s code=%d info=%s", path, response.Code, response.Info)
	}
	if err := json.Unmarshal(response.Data, output); err != nil {
		return fmt.Errorf("decode Console response for %s: %w", path, err)
	}
	return nil
}

// SharedSkill is the published Skill fixture reused by real integration cases.
type SharedSkill struct {
	Name    string
	Version string
	Content string
	Marker  string
}

// ProbeText returns a distinctive part of the Skill body that should appear
// in the model request after skill_load.
func (s SharedSkill) ProbeText() string {
	if s.Marker != "" {
		return "POLARIS_SKILL_MARKER=" + s.Marker
	}
	if index := strings.Index(s.Content, "POLARIS_SKILL_MARKER="); index >= 0 {
		line := s.Content[index:]
		if newline := strings.IndexByte(line, '\n'); newline >= 0 {
			line = line[:newline]
		}
		return strings.TrimSpace(line)
	}
	body := s.Content
	if strings.HasPrefix(strings.TrimSpace(body), "---") {
		lines := strings.Split(body, "\n")
		started := false
		end := 0
		for index, line := range lines {
			if strings.TrimSpace(line) != "---" {
				continue
			}
			if !started {
				started = true
				continue
			}
			end = index + 1
			break
		}
		if end > 0 && end < len(lines) {
			body = strings.Join(lines[end:], "\n")
		}
	}
	best := ""
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(line) > len(best) {
			best = line
		}
	}
	if best != "" {
		return best
	}
	if trimmed := strings.TrimSpace(body); trimmed != "" {
		return trimmed
	}
	return s.Name
}

// ConnectSharedSkill resolves the shared Skill configured by cloud fixtures
// and returns an SDK connection that can read and download it. It never
// creates or deletes the Skill.
func (c *Config) ConnectSharedSkill() (api.SDKContext, SharedSkill, error) {
	name := strings.TrimSpace(os.Getenv("POLARIS_SKILL_NAME"))
	version := strings.TrimSpace(os.Getenv("POLARIS_SKILL_VERSION"))
	if name == "" || version == "" {
		return nil, SharedSkill{}, errors.New(
			"shared Skill fixture is not configured: set POLARIS_SKILL_NAME and POLARIS_SKILL_VERSION",
		)
	}
	marker := strings.TrimSpace(os.Getenv("POLARIS_SKILL_MARKER"))
	var verified api.SDKContext
	var shared SharedSkill
	err := Eventually(context.Background(), c.RequestTimeout, 250*time.Millisecond, func() error {
		sdk, err := c.SDK(true)
		if err != nil {
			return err
		}
		skills := api.NewSkillAPIByContext(sdk)
		resource, err := skills.GetSkill(&api.GetSkillRequest{GetSkillRequest: model.GetSkillRequest{
			Namespace: c.Namespace,
			Name:      name,
			Version:   version,
		}})
		if err != nil {
			sdk.Destroy()
			return err
		}
		if resource == nil || resource.Name != name || resource.Namespace != c.Namespace {
			sdk.Destroy()
			return fmt.Errorf("shared Skill %s/%s identity is not visible", c.Namespace, name)
		}
		pkg, err := skills.DownloadSkill(&api.SkillDownloadRequest{SkillDownloadRequest: model.SkillDownloadRequest{
			Namespace: c.Namespace,
			Name:      name,
			Version:   version,
			Format:    model.SkillFormatZIP,
		}})
		if err != nil {
			sdk.Destroy()
			return err
		}
		if pkg == nil || len(pkg.Content) == 0 {
			sdk.Destroy()
			return errors.New("shared Skill ZIP is not visible")
		}
		content := resource.Content
		if packaged, zipErr := skillContentFromPackage(pkg.Content); zipErr == nil && packaged != "" {
			content = packaged
		}
		if strings.TrimSpace(content) == "" {
			sdk.Destroy()
			return errors.New("shared Skill SKILL.md content is empty")
		}
		verified = sdk
		shared = SharedSkill{Name: name, Version: version, Content: content, Marker: marker}
		return nil
	})
	if err != nil {
		if verified != nil {
			verified.Destroy()
		}
		return nil, SharedSkill{}, err
	}
	if verified == nil {
		return nil, SharedSkill{}, errors.New("verified shared Skill SDK is nil")
	}
	return verified, shared, nil
}

func skillContentFromPackage(data []byte) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	for _, file := range reader.File {
		if !strings.EqualFold(path.Base(file.Name), "SKILL.md") {
			continue
		}
		handle, err := file.Open()
		if err != nil {
			return "", err
		}
		raw, readErr := io.ReadAll(handle)
		closeErr := handle.Close()
		if readErr != nil {
			return "", readErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		return string(raw), nil
	}
	return "", errors.New("SKILL.md is missing from shared Skill package")
}

func (c *Config) ensureNamespace(ctx context.Context) error {
	response, err := c.consoleJSON(ctx, http.MethodPost, "/naming/v1/namespaces", []map[string]string{{
		"name": c.Namespace, "comment": owner,
	}})
	if err != nil {
		return err
	}
	if response.Code != 200000 && response.Code != 400201 {
		return fmt.Errorf("create namespace code=%d info=%s", response.Code, response.Info)
	}
	return nil
}

type consoleResponse struct {
	Code uint32          `json:"code"`
	Info string          `json:"info"`
	Data json.RawMessage `json:"data"`
}

func (c *Config) consoleJSON(
	ctx context.Context,
	method, path string,
	payload any,
) (*consoleResponse, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.ConsoleAddress()+path, body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	if c.ConsoleToken != "" {
		request.Header.Set("X-Polaris-Token", c.ConsoleToken)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8*1024*1024))
	if err != nil {
		return nil, err
	}
	var result consoleResponse
	decodeErr := json.Unmarshal(raw, &result)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if decodeErr != nil || result.Code == 0 {
			return nil, fmt.Errorf("console %s %s returned %d: %s",
				method, path, response.StatusCode, strings.TrimSpace(string(raw)))
		}
		return &result, nil
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("decode Console response: %w", decodeErr)
	}
	return &result, nil
}

func newRunID() string {
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(suffix[:])
}

func envString(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func envDuration(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}
