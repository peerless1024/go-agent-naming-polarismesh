/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package localip resolves the local IP used to reach a remote address.
package localip

import (
	"fmt"
	"net"
	"time"
)

// LocalHost returns the local IP of a connection to serverAddr. It follows the
// polaris-go quickstart getLocalHost approach: dial the server and read the
// local address of that connection, so a registered instance host is the
// address other processes use to reach this machine. A zero timeout waits
// without a deadline.
func LocalHost(serverAddr string, timeout time.Duration) (string, error) {
	conn, err := net.DialTimeout("tcp", serverAddr, timeout)
	if err != nil {
		return "", fmt.Errorf("dial %s: %w", serverAddr, err)
	}
	defer func() { _ = conn.Close() }()
	host, _, err := net.SplitHostPort(conn.LocalAddr().String())
	if err != nil {
		return "", fmt.Errorf("split local address %s: %w", conn.LocalAddr(), err)
	}
	return host, nil
}
