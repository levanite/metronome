package server_test

import (
	"net"
	"net/http"
	"testing"
	"time"
)

func TestAsyncActionIsServerOwned(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	ts, _ := newTestServer(t, "")
	port := ln.Addr().(*net.TCPAddr).Port
	_, host := call(t, ts, http.MethodPost, "/api/hosts", map[string]any{
		"name": "async-host", "address": "127.0.0.1", "port": port, "username": "root",
	}, "")
	hostID, _ := host["id"].(string)

	status, body := call(t, ts, http.MethodPost, "/api/modules/probe/actions/check?async=1",
		map[string]any{"hostId": hostID}, "")
	if status != http.StatusAccepted {
		t.Fatalf("async start status = %d, body = %v", status, body)
	}
	op, _ := body["operation"].(map[string]any)
	opID, _ := op["id"].(string)
	if opID == "" {
		t.Fatalf("missing operation id: %v", body)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatalf("operation did not finish: %v", op)
		}
		code, got := call(t, ts, http.MethodGet, "/api/operations/"+opID, nil, "")
		if code != http.StatusOK {
			t.Fatalf("get operation status = %d", code)
		}
		op, _ = got["operation"].(map[string]any)
		switch op["status"] {
		case "done":
			if op["result"] == nil {
				t.Fatalf("operation finished without result: %v", op)
			}
			return
		case "error":
			t.Fatalf("operation failed: %v", op)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAsyncActionRejectsUnknownActionBeforeStarting(t *testing.T) {
	ts, _ := newTestServer(t, "")
	status, _ := call(t, ts, http.MethodPost, "/api/modules/probe/actions/nope?async=1", map[string]any{}, "")
	if status != http.StatusNotFound {
		t.Fatalf("unknown async action status = %d, want %d", status, http.StatusNotFound)
	}
}
