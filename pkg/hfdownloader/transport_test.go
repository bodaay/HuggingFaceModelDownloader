// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

package hfdownloader

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestDefaultTransportUsesParallelHTTP1Connections(t *testing.T) {
	var mu sync.Mutex
	protos := map[string]int{}
	remotes := map[string]struct{}{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		protos[r.Proto]++
		remotes[r.RemoteAddr] = struct{}{}
		mu.Unlock()
		// Hold the request briefly so concurrent requests overlap and force
		// separate connections when multiplexing is unavailable.
		time.Sleep(150 * time.Millisecond)
		_, _ = io.WriteString(w, "ok")
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())

	run := func(useHTTP2 bool) (map[string]int, int) {
		mu.Lock()
		protos = map[string]int{}
		remotes = map[string]struct{}{}
		mu.Unlock()

		tr := newBaseTransport(useHTTP2)
		tr.TLSClientConfig = &tls.Config{RootCAs: pool}
		client := &http.Client{Transport: tr}
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp, err := client.Get(srv.URL)
				if err != nil {
					t.Errorf("GET: %v", err)
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}()
		}
		wg.Wait()
		tr.CloseIdleConnections()

		mu.Lock()
		defer mu.Unlock()
		p := map[string]int{}
		for k, v := range protos {
			p[k] = v
		}
		return p, len(remotes)
	}

	protosSeen, conns := run(false)
	if protosSeen["HTTP/1.1"] != 2 {
		t.Errorf("default transport protocols = %v, want two HTTP/1.1 requests", protosSeen)
	}
	if conns < 2 {
		t.Errorf("default transport used %d TCP connection(s), want at least 2 (one per request)", conns)
	}

	protosSeen, conns = run(true)
	if protosSeen["HTTP/2.0"] != 2 {
		t.Errorf("HTTP/2 transport protocols = %v, want two HTTP/2.0 requests", protosSeen)
	}
	if conns != 1 {
		t.Errorf("HTTP/2 transport used %d TCP connections, want 1 multiplexed connection", conns)
	}
}
