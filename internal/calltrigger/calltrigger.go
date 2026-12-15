/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package calltrigger serves a loopback endpoint that replays one round of
// Agent and MCP calls on demand.
package calltrigger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"time"
)

// ErrRoundBusy reports that another call round is still running.
var ErrRoundBusy = errors.New("a call round is already running")

// RoundFunc replays one round of Agent and MCP calls.
type RoundFunc func(context.Context) error

// Runner serializes call rounds so the initial round and triggered rounds
// never overlap.
type Runner struct {
	run RoundFunc

	mutex  sync.Mutex
	busy   bool
	rounds int
}

// NewRunner returns a runner that executes run for each call round.
func NewRunner(run RoundFunc) *Runner {
	return &Runner{run: run}
}

// Replay runs one round and returns its sequence number. It returns
// ErrRoundBusy without running anything while another round is in progress.
func (r *Runner) Replay(ctx context.Context) (int, error) {
	r.mutex.Lock()
	if r.busy {
		rounds := r.rounds
		r.mutex.Unlock()
		return rounds, ErrRoundBusy
	}
	r.busy = true
	r.rounds++
	round := r.rounds
	r.mutex.Unlock()
	defer func() {
		r.mutex.Lock()
		r.busy = false
		r.mutex.Unlock()
	}()
	return round, r.run(ctx)
}

// response is the JSON body returned by the trigger endpoints.
type response struct {
	Status    string  `json:"status"`
	Round     int     `json:"round"`
	ElapsedMS float64 `json:"elapsed_ms,omitempty"`
	Error     string  `json:"error,omitempty"`
}

// NewHandler serves POST /trigger and GET /healthz. Rounds run with ctx, so a
// client disconnect does not abort a round in progress.
func NewHandler(ctx context.Context, runner *Runner) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/trigger", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, response{
				Status: "error",
				Error:  "use POST /trigger",
			})
			return
		}
		started := time.Now()
		round, err := runner.Replay(ctx)
		switch {
		case errors.Is(err, ErrRoundBusy):
			writeJSON(w, http.StatusConflict, response{
				Status: "busy",
				Round:  round,
				Error:  err.Error(),
			})
		case err != nil:
			log.Printf("Trigger round %d failed: %v", round, err)
			writeJSON(w, http.StatusInternalServerError, response{
				Status:    "error",
				Round:     round,
				ElapsedMS: elapsedMillis(started),
				Error:     err.Error(),
			})
		default:
			elapsed := elapsedMillis(started)
			log.Printf("Trigger round %d completed in %.3f ms", round, elapsed)
			writeJSON(w, http.StatusOK, response{
				Status:    "ok",
				Round:     round,
				ElapsedMS: elapsed,
			})
		}
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, response{
				Status: "error",
				Error:  "use GET /healthz",
			})
			return
		}
		writeJSON(w, http.StatusOK, response{Status: "ok"})
	})
	return mux
}

func writeJSON(w http.ResponseWriter, status int, body response) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func elapsedMillis(started time.Time) float64 {
	return float64(time.Since(started).Nanoseconds()) / float64(time.Millisecond)
}

// LoopbackHost validates that addr binds a loopback host and returns the
// host:port to bind.
func LoopbackHost(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid trigger address %q: %w", addr, err)
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return "", fmt.Errorf("trigger address must bind a loopback host, got %q", host)
	}
	return net.JoinHostPort(host, port), nil
}

// listenLoopback binds addr only when its host is a loopback address.
func listenLoopback(addr string) (net.Listener, error) {
	target, err := LoopbackHost(addr)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", target)
	if err != nil {
		return nil, fmt.Errorf("listen on trigger address %q: %w", addr, err)
	}
	return listener, nil
}

// Start serves the replay endpoint until ctx is canceled.
func Start(ctx context.Context, addr string, runner *Runner) error {
	listener, err := listenLoopback(addr)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler:           NewHandler(ctx, runner),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("Trigger server stopped: %v", err)
		}
	}()
	log.Printf("Trigger ready: curl -X POST http://%s/trigger replays one round of calls",
		listener.Addr().String())
	return nil
}
