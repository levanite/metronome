package modules

import (
	"encoding/json"
	"net"
	"strconv"
	"time"

	"homelab/internal/apperr"
	"homelab/internal/store"
)

type ProbeResult struct {
	Status    string `json:"status"`
	LatencyMs int    `json:"latencyMs"`
	Detail    string `json:"detail"`
}

const (
	probeDefaultTimeout = 3 * time.Second
	probeMaxTimeout     = 60 * time.Second
)

// probeConfig is the module config shape under `probe` in the definitive config.
type probeConfig struct {
	TimeoutMs int `json:"timeoutMs"`
}

// probeTimeout reads probe.timeoutMs from the definitive config. Missing or
// invalid values fall back to the default, and the upper bound keeps a typo from
// stalling the monitor.
func probeTimeout(st *store.Store) time.Duration {
	raw := st.ModuleConfig()["probe"]
	if len(raw) == 0 {
		return probeDefaultTimeout
	}
	var cfg probeConfig
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg.TimeoutMs <= 0 {
		return probeDefaultTimeout
	}
	d := time.Duration(cfg.TimeoutMs) * time.Millisecond
	if d > probeMaxTimeout {
		return probeMaxTimeout
	}
	return d
}

func validateProbeConfig(_ map[string]bool, raw json.RawMessage) error {
	var cfg probeConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return apperr.New(400, "probe: %v", err)
	}
	if cfg.TimeoutMs < 0 || cfg.TimeoutMs > 60000 {
		return apperr.New(400, "probe: timeoutMs must be between 0 and 60000")
	}
	return nil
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
		ValidateConfig: validateProbeConfig,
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
					result := tcpProbe(host.Address, host.Port, probeTimeout(ctx.Store))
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
