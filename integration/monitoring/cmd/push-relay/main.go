/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package main forwards a monitoring run's v2 PUTs and records batches accepted by the gateway.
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
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	groupPath     = "/metrics/job/polaris-client/callee_instance_type/"
	legacyPath    = "/metrics/job/polaris-client/instance"
	versionHeader = "X-Polaris-Metrics-Version"
	contextHeader = "X-Polaris-Metrics-SDK-Context-ID"
	batchHeader   = "X-Polaris-Metrics-Batch-ID"
	minuteHeader  = "X-Polaris-Metrics-Completed-Minute"
	receiptHeader = "X-Polaris-Metrics-Accepted-Batch-ID"
	maxBody       = 16 << 20
)

type batchRecord struct {
	SDKContextID   string `json:"sdk_context_id"`
	BatchID        string `json:"batch_id"`
	Minute         int64  `json:"completed_minute"`
	InstanceType   string `json:"callee_instance_type"`
	GatewayStatus  int    `json:"gateway_status"`
	GatewayReceipt string `json:"gateway_receipt,omitempty"`
	Body           string `json:"prometheus_text"`
}

type acceptedBatch struct {
	SDKContextID   string `json:"sdk_context_id"`
	BatchID        string `json:"batch_id"`
	Minute         int64  `json:"completed_minute"`
	InstanceType   string `json:"callee_instance_type"`
	GatewayStatus  int    `json:"gateway_status"`
	GatewayReceipt string `json:"gateway_receipt,omitempty"`
}

type relay struct {
	upstream  *url.URL
	client    *http.Client
	token     string
	dir       string
	namespace string
	services  map[string]string

	mu      sync.Mutex
	records map[recordKey]batchRecord
}

type recordKey struct {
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
		services: map[string]string{"agent": agent, "mcp": mcp}, records: make(map[recordKey]batchRecord),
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
	_, validType := p.services[instanceType]
	minute, err := strconv.ParseInt(r.Header.Get(minuteHeader), 10, 64)
	batch := batchRecord{SDKContextID: r.Header.Get(contextHeader), BatchID: r.Header.Get(batchHeader),
		InstanceType: instanceType, Minute: minute}
	if !matchesPath || !validType || r.URL.RawQuery != "" || r.Header.Get(versionHeader) != "2" ||
		batch.SDKContextID == "" || batch.BatchID == "" || err != nil || minute <= 0 || minute%60 != 0 {
		http.Error(w, "invalid v2 batch in monitoring run", http.StatusBadRequest)
		return
	}
	defer func() { _ = r.Body.Close() }()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		http.Error(w, "could not read batch body", http.StatusBadRequest)
		return
	}
	batch.Body = string(body)

	status, receipt, err := p.forward(r.Context(), r.Header, batch, body)
	if err != nil {
		log.Printf("%s push failed: %v", instanceType, err)
		http.Error(w, "gateway delivery failed, see push-relay.log", status)
		return
	}
	batch.GatewayStatus = status
	batch.GatewayReceipt = receipt
	if err := p.record(batch); err != nil {
		log.Printf("record %s batch: %v", instanceType, err)
		http.Error(w, "cannot record accepted gateway batch", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(status)
}

func (p *relay) forward(ctx context.Context, headers http.Header, batch batchRecord, body []byte) (int, string, error) {
	target := p.upstream.JoinPath(groupPath + batch.InstanceType)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target.String(), bytes.NewReader(body))
	if err != nil {
		return http.StatusBadGateway, "", err
	}
	for _, key := range []string{versionHeader, contextHeader, batchHeader, minuteHeader, "Content-Type"} {
		req.Header.Set(key, headers.Get(key))
	}
	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return http.StatusBadGateway, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	receipt := resp.Header.Get(receiptHeader)
	switch resp.StatusCode {
	case http.StatusOK, http.StatusAccepted:
		if receipt == "" {
			return http.StatusBadGateway, "", fmt.Errorf("upstream did not return a durable batch receipt")
		}
		if receipt != batch.BatchID {
			return http.StatusBadGateway, "", fmt.Errorf("upstream returned a receipt for a different batch")
		}
		return resp.StatusCode, receipt, nil
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return http.StatusBadGateway, "", fmt.Errorf("upstream does not serve the metrics endpoint (HTTP %d)", resp.StatusCode)
	default:
		status := resp.StatusCode
		if status < http.StatusBadRequest {
			status = http.StatusBadGateway
		}
		return status, "", fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}
}

func (p *relay) record(batch batchRecord) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := recordKey{batch.InstanceType, batch.SDKContextID, batch.BatchID}
	if previous, ok := p.records[key]; ok {
		if previous.Minute != batch.Minute || previous.Body != batch.Body {
			return errors.New("batch key already recorded for different metrics")
		}
		return nil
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
	accepted, err := json.Marshal(acceptedBatch{
		SDKContextID: batch.SDKContextID, BatchID: batch.BatchID, Minute: batch.Minute,
		InstanceType: batch.InstanceType, GatewayStatus: batch.GatewayStatus,
		GatewayReceipt: batch.GatewayReceipt,
	})
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(p.dir, "push-"+batch.InstanceType+".accepted.json"), accepted); err != nil {
		return err
	}
	p.records[key] = batch
	return nil
}

func writeAtomic(path string, contents []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, contents, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
