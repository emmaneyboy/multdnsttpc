package core

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// PingRequest is the JSON payload accepted by Engine.Ping.
type PingRequest struct {
	CloneID          string `json:"cloneId"`
	Target           string `json:"target"`
	TimeoutMs        int    `json:"timeoutMs"`
	IncludeResolvers bool   `json:"includeResolvers"`
}

// PingTarget is a single reachability result.
type PingTarget struct {
	OK    bool   `json:"ok"`
	RTTMs int64  `json:"rttMs"`
	Error string `json:"error"`
}

// PingClone is the per-clone diagnostic row.
type PingClone struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	State         string `json:"state"`
	OK            bool   `json:"ok"`
	RTTMs         int64  `json:"rttMs"`
	Error         string `json:"error"`
	Target        string `json:"target"`
	UptimeMs      int64  `json:"uptimeMs"`
	Resolver      string `json:"resolver"`
	Failures      int    `json:"failures"`
	SoftFailures  int    `json:"softFailures"`
	Score         int64  `json:"score"`
	ResolverScore int64  `json:"resolverScore"`
	LastError     string `json:"lastError"`
}

// PingResolver is the per-resolver diagnostic row.
type PingResolver struct {
	ID                  string  `json:"id"`
	Name                string  `json:"name"`
	Address             string  `json:"address"`
	Type                string  `json:"type"`
	OK                  bool    `json:"ok"`
	RTTMs               int64   `json:"rttMs"`
	Error               string  `json:"error"`
	Score               int64   `json:"score"`
	SuccessRate         float64 `json:"successRate"`
	Timeouts            int64   `json:"timeouts"`
	ConsecutiveFailures int     `json:"consecutiveFailures"`
	InUse               int     `json:"inUse"`
	Healthy             bool    `json:"healthy"`
	LastError           string  `json:"lastError"`
}

// PingReport is the JSON payload returned by Engine.Ping.
type PingReport struct {
	Target     string         `json:"target"`
	Overall    PingTarget     `json:"overall"`
	Clones     []PingClone    `json:"clones"`
	Resolvers  []PingResolver `json:"resolvers"`
	StartedAt  int64          `json:"startedAt"`
	DurationMs int64          `json:"durationMs"`
	Message    string         `json:"message"`
}

// Ping runs a non-disruptive diagnostic against clones and resolvers. It
// never tears down or restarts an active transport.
func (e *Engine) Ping(requestJSON string) string {
	started := time.Now()
	var req PingRequest
	if strings.TrimSpace(requestJSON) != "" {
		if err := json.Unmarshal([]byte(requestJSON), &req); err != nil {
			return mustJSON(PingReport{
				StartedAt: started.UnixMilli(),
				Clones:    []PingClone{},
				Resolvers: []PingResolver{},
				Message:   "invalid ping request: " + err.Error(),
			})
		}
	}
	if req.TimeoutMs <= 0 {
		req.TimeoutMs = 6000
	}
	if req.TimeoutMs > 30000 {
		req.TimeoutMs = 30000
	}
	cfg := e.config()
	if strings.TrimSpace(req.Target) == "" {
		req.Target = cfg.KeepAliveTarget
	}
	if !strings.Contains(req.Target, ":") {
		req.Target += ":443"
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond

	report := PingReport{
		Target:    req.Target,
		StartedAt: started.UnixMilli(),
		Clones:    []PingClone{},
		Resolvers: []PingResolver{},
	}

	clones := e.cloneList()
	if req.CloneID != "" {
		filtered := make([]*clone, 0, 1)
		for _, c := range clones {
			if c.cfg.ID == req.CloneID {
				filtered = append(filtered, c)
			}
		}
		clones = filtered
	}

	cloneResults := make([]PingClone, len(clones))
	var wg sync.WaitGroup
	for i, c := range clones {
		wg.Add(1)
		go func(i int, c *clone) {
			defer wg.Done()
			cloneResults[i] = pingClone(c, req.Target, timeout)
		}(i, c)
	}
	wg.Wait()
	report.Clones = cloneResults

	var bestClone *PingClone
	for i := range cloneResults {
		if cloneResults[i].OK && (bestClone == nil || cloneResults[i].RTTMs < bestClone.RTTMs) {
			bestClone = &cloneResults[i]
		}
	}
	if bestClone != nil {
		report.Overall = PingTarget{OK: true, RTTMs: bestClone.RTTMs}
		report.Message = fmt.Sprintf("reachable through %s", bestClone.Name)
	}

	if req.IncludeResolvers {
		resolvers := uniqueResolvers(e)
		resolverResults := make([]PingResolver, len(resolvers))
		var rwg sync.WaitGroup
		for i, r := range resolvers {
			rwg.Add(1)
			go func(i int, r ResolverConfig) {
				defer rwg.Done()
				resolverResults[i] = pingResolver(e, r, timeout)
			}(i, r)
		}
		rwg.Wait()
		live := e.resolvers.snapshot(cfg)
		liveByKey := make(map[string]ResolverSnapshot, len(live))
		for _, row := range live {
			liveByKey[row.Key] = row
		}
		for i := range resolverResults {
			key := resolverKey(ResolverConfig{Type: resolverResults[i].Type, Address: resolverResults[i].Address})
			if row, ok := liveByKey[key]; ok {
				resolverResults[i].Score = row.Score
				resolverResults[i].SuccessRate = row.SuccessRate
				resolverResults[i].Timeouts = row.Timeouts
				resolverResults[i].ConsecutiveFailures = row.ConsecutiveFailures
				resolverResults[i].InUse = row.InUse
				resolverResults[i].Healthy = row.Healthy
				resolverResults[i].LastError = row.LastError
			}
		}
		report.Resolvers = resolverResults
	}

	if !report.Overall.OK && len(report.Resolvers) > 0 {
		minRTT := int64(0)
		any := false
		for _, r := range report.Resolvers {
			if r.OK {
				any = true
				if minRTT == 0 || r.RTTMs < minRTT {
					minRTT = r.RTTMs
				}
			}
		}
		if any {
			report.Overall = PingTarget{OK: true, RTTMs: minRTT}
			report.Message = "resolvers are reachable, but no clone completed the tunnel probe"
		}
	}
	if !report.Overall.OK {
		report.Overall = PingTarget{OK: false, Error: "all probes failed"}
		if report.Message == "" {
			report.Message = "no clone or resolver responded"
		}
	}

	report.DurationMs = time.Since(started).Milliseconds()
	e.logs.infof("ping", "diagnostics finished in %dms: %s", report.DurationMs, report.Message)
	return mustJSON(report)
}

func pingClone(c *clone, target string, timeout time.Duration) PingClone {
	out := PingClone{
		ID:     c.cfg.ID,
		Name:   c.cfg.Name,
		State:  string(c.stateNow()),
		Target: target,
	}
	c.mu.RLock()
	if !c.startedAt.IsZero() {
		out.UptimeMs = time.Since(c.startedAt).Milliseconds()
	}
	out.Resolver = c.resolver
	out.Failures = c.failures
	out.SoftFailures = c.softFailures
	out.LastError = c.lastErr
	resolverKey := c.resolverKey
	c.mu.RUnlock()
	out.Score = c.adaptiveScore()
	if resolverKey != "" && c.engine != nil && c.engine.resolvers != nil {
		out.ResolverScore = c.engine.resolvers.scoreByKey(resolverKey)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	start := time.Now()
	conn, err := c.dialRaw(ctx, target)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	_ = conn.Close()
	out.OK = true
	out.RTTMs = time.Since(start).Milliseconds()
	return out
}

func uniqueResolvers(e *Engine) []ResolverConfig {
	cfg := e.config()
	seen := map[string]bool{}
	out := []ResolverConfig{}
	for _, c := range cfg.Clones {
		for _, r := range c.Resolvers {
			if seen[r.Address] {
				continue
			}
			seen[r.Address] = true
			out = append(out, r)
		}
	}
	return out
}

func pingResolver(e *Engine, r ResolverConfig, timeout time.Duration) PingResolver {
	out := PingResolver{ID: r.ID, Name: r.Name, Address: r.Address, Type: r.Type}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	start := time.Now()
	if err := resolverProbe(ctx, e, r, timeout); err != nil {
		out.Error = err.Error()
		if e.resolvers != nil {
			e.resolvers.recordFailure(r, err, isTimeoutError(err))
		}
		return out
	}
	elapsed := time.Since(start)
	out.OK = true
	out.RTTMs = elapsed.Milliseconds()
	if e.resolvers != nil {
		e.resolvers.recordSuccess(r, elapsed)
	}
	return out
}

func resolverProbe(ctx context.Context, e *Engine, r ResolverConfig, timeout time.Duration) error {
	switch strings.ToLower(r.Type) {
	case "doh":
		host, err := dohHost(r.Address)
		if err != nil {
			return err
		}
		return tlsReachability(ctx, e, net.JoinHostPort(host, "443"), host, timeout)
	case "dot":
		host := r.Address
		serverName := host
		if h, _, err := net.SplitHostPort(host); err == nil {
			serverName = h
		}
		return tlsReachability(ctx, e, host, serverName, timeout)
	default:
		return dnsExchange(ctx, e, "udp", r.Address, timeout)
	}
}

func tlsReachability(ctx context.Context, e *Engine, address, serverName string, timeout time.Duration) error {
	dialer := &net.Dialer{Timeout: timeout, Control: e.control, Resolver: e.dnsResolver()}
	tlsDialer := &tls.Dialer{
		NetDialer: dialer,
		Config:    &tls.Config{InsecureSkipVerify: true, ServerName: serverName},
	}
	conn, err := tlsDialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	return conn.Close()
}

func dohHost(raw string) (string, error) {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Hostname() == "" {
		return "", errors.New("doh url has no host")
	}
	return u.Hostname(), nil
}

func dnsExchange(ctx context.Context, e *Engine, network, address string, timeout time.Duration) error {
	dialer := &net.Dialer{Timeout: timeout, Control: e.control}
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(buildDNSProbeQuery()); err != nil {
		return err
	}
	buf := make([]byte, 1024)
	_, err = conn.Read(buf)
	return err
}

// buildDNSProbeQuery builds a minimal A query for example.com. Any valid DNS
// answer proves resolver reachability; the content is irrelevant.
func buildDNSProbeQuery() []byte {
	id := uint16(time.Now().UnixNano() & 0xffff)
	buf := make([]byte, 0, 32)
	buf = append(buf, byte(id>>8), byte(id), 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00)
	for _, label := range strings.Split("example.com", ".") {
		buf = append(buf, byte(len(label)))
		buf = append(buf, label...)
	}
	buf = append(buf, 0x00, 0x00, 0x01, 0x00, 0x01)
	return buf
}
