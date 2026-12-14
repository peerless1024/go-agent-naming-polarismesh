/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package main forwards a monitoring run's v2 PUTs and records durable receipts.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
)

const (
	groupPath     = "/metrics/v2/job/polaris-client/callee_instance_type/"
	oldGroupPath  = "/metrics/job/polaris-client/callee_instance_type/"
	legacyPath    = "/metrics/job/polaris-client/instance"
	versionHeader = "X-Polaris-Metrics-Version"
	contextHeader = "X-Polaris-Metrics-SDK-Context-ID"
	batchHeader   = "X-Polaris-Metrics-Batch-ID"
	minuteHeader  = "X-Polaris-Metrics-Completed-Minute"
	receiptHeader = "X-Polaris-Metrics-Accepted-Batch-ID"
	maxBody       = 16 << 20
)

type receipt struct {
	SDKContextID string `json:"sdk_context_id"`
	BatchID      string `json:"batch_id"`
	Minute       int64  `json:"completed_minute"`
	InstanceType string `json:"callee_instance_type"`
	Body         string `json:"prometheus_text"`
}

type relay struct {
	upstream  *url.URL
	client    *http.Client
	token     string
	dir       string
	namespace string
	services  map[string]string

	mu       sync.Mutex
	receipts map[receiptKey]receipt
}

type receiptKey struct {
	InstanceType string
	SDKContextID string
	BatchID      string
}

func main() {
	namespace := flag.String("namespace", "", "Polaris namespace")
	agent := flag.String("agent-service", "", "Agent service")
	mcp := flag.String("mcp-service", "", "MCP service")
	dir := flag.String("run-dir", "", "Monitoring run directory")
	flag.Parse()
	proxy, err := newRelay(os.Getenv("POLARIS_PUSHGATEWAY_ADDRESS"), os.Getenv("PUSHGATEWAY_TOKEN"),
		*dir, *namespace, *agent, *mcp)
	if err != nil {
		log.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	address := "http://" + listener.Addr().String()
	if err := writeAtomic(filepath.Join(*dir, "push-relay.address"), []byte(address+"\n")); err != nil {
		log.Fatal(err)
	}
	log.Printf("Push relay ready at %s", address)
	server := &http.Server{Handler: proxy, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	log.Fatal(server.Serve(listener))
}

func newRelay(address, token, dir, namespace, agent, mcp string) (*relay, error) {
	upstream, err := url.Parse(address)
	if err != nil || (upstream.Scheme != "http" && upstream.Scheme != "https") || upstream.Hostname() == "" ||
		upstream.User != nil || upstream.RawQuery != "" || upstream.ForceQuery || strings.Contains(address, "#") {
		return nil, errors.New("pushgateway must be an HTTP(S) base address without credentials, query, or fragment")
	}
	if dir == "" || namespace == "" || agent == "" || mcp == "" {
		return nil, errors.New("run directory, namespace and both service names are required")
	}
	if err := os.Mkdir(filepath.Join(dir, "push-receipts"), 0700); err != nil {
		return nil, fmt.Errorf("create run receipts directory: %w", err)
	}
	return &relay{
		upstream: upstream, token: token, dir: dir, namespace: namespace,
		services: map[string]string{"agent": agent, "mcp": mcp}, receipts: make(map[receiptKey]receipt),
		client: &http.Client{Timeout: 4 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func (p *relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, legacyPath+"/") || strings.HasPrefix(r.URL.Path, legacyPath+"@base64/") {
		// This is the test caller's auxiliary v1 group. Only forward v2 call metrics.
		if r.Method == http.MethodPut || r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusAccepted)
			return
		}
	}
	if r.Method != http.MethodPut {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	instanceType, matchesPath := strings.CutPrefix(r.URL.Path, groupPath)
	if !matchesPath {
		instanceType, matchesPath = strings.CutPrefix(r.URL.Path, oldGroupPath)
	}
	service, validType := p.services[instanceType]
	minute, err := strconv.ParseInt(r.Header.Get(minuteHeader), 10, 64)
	batch := receipt{SDKContextID: r.Header.Get(contextHeader), BatchID: r.Header.Get(batchHeader),
		InstanceType: instanceType, Minute: minute}
	if !matchesPath || !validType || r.URL.RawQuery != "" || r.Header.Get(versionHeader) != "2" ||
		batch.SDKContextID == "" || batch.BatchID == "" || err != nil || minute <= 0 || minute%60 != 0 {
		http.Error(w, "invalid v2 batch in monitoring run", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		http.Error(w, "could not read batch body", http.StatusBadRequest)
		return
	}
	if err := validateBody(body, p.namespace, service); err != nil {
		log.Printf("%s batch failed membership check: %v", instanceType, err)
		http.Error(w, "batch has invalid metrics or has samples outside this monitoring run", http.StatusBadRequest)
		return
	}
	batch.Body = string(body)

	status, err := p.forward(r.Context(), r.Header, batch, body)
	if err != nil {
		log.Printf("%s push failed: %v", instanceType, err)
		http.Error(w, "gateway delivery failed, see push-relay.log", status)
		return
	}
	if err := p.record(batch); err != nil {
		log.Printf("record %s receipt: %v", instanceType, err)
		http.Error(w, "cannot record gateway receipt", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set(receiptHeader, batch.BatchID)
	w.WriteHeader(status)
}

func (p *relay) forward(ctx context.Context, headers http.Header, batch receipt, body []byte) (int, error) {
	target := p.upstream.JoinPath(groupPath + batch.InstanceType)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target.String(), bytes.NewReader(body))
	if err != nil {
		return http.StatusBadGateway, err
	}
	for _, key := range []string{versionHeader, contextHeader, batchHeader, minuteHeader, "Content-Type"} {
		req.Header.Set(key, headers.Get(key))
	}
	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch resp.StatusCode {
	case http.StatusOK, http.StatusAccepted:
		if resp.Header.Get(receiptHeader) != batch.BatchID {
			return http.StatusBadGateway, fmt.Errorf("upstream HTTP %d has no matching durable receipt", resp.StatusCode)
		}
		return resp.StatusCode, nil
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return http.StatusBadGateway, fmt.Errorf("upstream does not serve the v2 endpoint (HTTP %d)", resp.StatusCode)
	default:
		status := resp.StatusCode
		if status < http.StatusBadRequest {
			status = http.StatusBadGateway
		}
		return status, fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}
}

func validateBody(body []byte, namespace, service string) error {
	var parser expfmt.TextParser
	families, err := parser.TextToMetricFamilies(bytes.NewReader(body))
	if err != nil {
		return err
	}
	if len(families["upstream_rq_total"].GetMetric()) == 0 {
		return errors.New("missing upstream_rq_total")
	}
	for name, family := range families {
		if !strings.HasPrefix(name, "upstream_rq_") || family.GetType() != dto.MetricType_GAUGE {
			return fmt.Errorf("unexpected metric %q", name)
		}
		for _, m := range family.GetMetric() {
			var gotNS, gotService string
			for _, label := range m.GetLabel() {
				switch label.GetName() {
				case "callee_namespace":
					gotNS = label.GetValue()
				case "callee_service":
					gotService = label.GetValue()
				}
			}
			if gotNS != namespace || gotService != service {
				return fmt.Errorf("unexpected namespace or service in %q", name)
			}
		}
	}
	return nil
}

func (p *relay) record(batch receipt) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := receiptKey{batch.InstanceType, batch.SDKContextID, batch.BatchID}
	if previous, ok := p.receipts[key]; ok {
		if previous != batch {
			return errors.New("receipt key already recorded for a different batch")
		}
		return nil
	}
	batches := []receipt{batch}
	for _, previous := range p.receipts {
		if previous.InstanceType == batch.InstanceType {
			batches = append(batches, previous)
		}
	}
	content, err := aggregate(batches)
	if err != nil {
		return err
	}
	data, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(key.InstanceType + "\n" + key.SDKContextID + "\n" + key.BatchID))
	path := filepath.Join(p.dir, "push-receipts", fmt.Sprintf("%x.json", digest))
	if err := writeAtomic(path, data); err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(p.dir, "push-"+batch.InstanceType+".metrics"), content); err != nil {
		return err
	}
	p.receipts[key] = batch
	return nil
}

func aggregate(batches []receipt) ([]byte, error) {
	families := make(map[string]*dto.MetricFamily)
	series := make(map[string]map[string]*dto.Metric)
	for _, batch := range batches {
		var parser expfmt.TextParser
		input, err := parser.TextToMetricFamilies(strings.NewReader(batch.Body))
		if err != nil {
			return nil, err
		}
		for name, family := range input {
			if families[name] == nil {
				families[name] = &dto.MetricFamily{Name: family.Name, Help: family.Help, Type: family.Type}
				series[name] = make(map[string]*dto.Metric)
			}
			for _, sample := range family.GetMetric() {
				sort.Slice(sample.Label, func(i, j int) bool { return sample.Label[i].GetName() < sample.Label[j].GetName() })
				var b strings.Builder
				for _, label := range sample.Label {
					b.WriteString(label.GetName())
					b.WriteString(strconv.Quote(label.GetValue()))
				}
				key := b.String()
				current := series[name][key]
				if current == nil {
					series[name][key] = sample
					continue
				}
				value := sample.GetGauge().GetValue()
				previous := current.GetGauge().GetValue()
				switch name {
				case "upstream_rq_min_timeout":
					value = math.Min(previous, value)
				case "upstream_rq_max_timeout":
					value = math.Max(previous, value)
				default:
					value += previous
				}
				current.Gauge.Value = &value
			}
		}
	}
	names := make([]string, 0, len(families))
	for name := range families {
		names = append(names, name)
	}
	sort.Strings(names)
	var out bytes.Buffer
	for _, name := range names {
		family := families[name]
		keys := make([]string, 0, len(series[name]))
		for key := range series[name] {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			family.Metric = append(family.Metric, series[name][key])
		}
		if _, err := expfmt.MetricFamilyToText(&out, family); err != nil {
			return nil, err
		}
	}
	return out.Bytes(), nil
}

func writeAtomic(path string, contents []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, contents, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
