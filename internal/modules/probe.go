package modules

import (
	"net"
	"strconv"
	"time"

	"homelab/internal/apperr"
)

type ProbeResult struct {
	Status    string `json:"status"`
	LatencyMs int    `json:"latencyMs"`
	Detail    string `json:"detail"`
}

// Probe is the first concrete module: it checks host reachability over TCP.
func Probe() *Module {
	return &Module{
		ID:          "probe",
		Name:        "Host status",
		Description: "Checks whether a host accepts a TCP connection and records latency. Foundation for up/down monitoring.",
		Category:    "monitoring",
		ConfigSchema: []Field{
			{Name: "timeoutMs", Type: "number", Label: "Timeout (ms)", Default: 3000},
		},
		Actions: []Action{
			{
				ID:          "check",
				Name:        "Check now",
				Description: "TCP-connect to the host and record up/down.",
				InputSchema: []Field{
					{Name: "hostId", Type: "string", Label: "Host", Required: true},
				},
				Run: func(ctx *Context, input map[string]any) (any, error) {
					hostID, _ := input["hostId"].(string)
					host, ok := ctx.Store.GetHost(hostID)
					if !ok {
						return nil, apperr.New(404, "host not found")
					}
					result := tcpProbe(host.Address, host.Port, 3*time.Second)
					if _, err := ctx.Store.RecordStatus(host.ID, result.Status, result.LatencyMs, result.Detail); err != nil {
						return nil, err
					}
					return result, nil
				},
			},
		},
	}
}

func tcpProbe(address string, port int, timeout time.Duration) ProbeResult {
	start := time.Now()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(address, strconv.Itoa(port)), timeout)
	latency := int(time.Since(start).Milliseconds())
	if err != nil {
		return ProbeResult{Status: "down", LatencyMs: latency, Detail: err.Error()}
	}
	_ = conn.Close()
	return ProbeResult{Status: "up", LatencyMs: latency, Detail: "tcp connect ok"}
}
