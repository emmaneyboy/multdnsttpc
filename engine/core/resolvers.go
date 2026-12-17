package core

import (
	"context"
	"errors"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	resolverWindowSize       = 20
	resolverDefaultRTT       = 350.0
	resolverUnknownScore     = 420.0
	resolverLoadPenalty      = 300
	resolverPreferredBonus   = 40
	resolverProbeInterval    = 20 * time.Second
	resolverDegradedProbeInt = 8 * time.Second
	resolverProbeTimeout     = 4 * time.Second
	resolverProbeMinGap      = 5 * time.Second
	resolverConnectProbeMax  = 2500 * time.Millisecond
)

type resolverOutcome struct {
	ok      bool
	timeout bool
	at      time.Time
}

type resolverStat struct {
	cfg ResolverConfig

	outcomes []resolverOutcome
	ewmaRTT  float64
	ewmaSet  bool

	successes   int64
	failures    int64
	timeouts    int64
	softFailures int
	consecutive int
	lastError   string
	lastChecked time.Time
	lastOK      time.Time
	lastProbe   time.Time
	inUse       int
}

// resolverRegistry is the per-engine, continuous resolver health scorer.
// It survives clone reconnects and UpdateConfig so a throttled resolver is
// remembered and avoided while healthy fallbacks recover in the background.
type resolverRegistry struct {
	mu        sync.Mutex
	stats     map[string]*resolverStat
	claims    map[string]string // cloneID -> resolver key
	lastNudge map[string]time.Time
}

func newResolverRegistry() *resolverRegistry {
	return &resolverRegistry{
		stats:     make(map[string]*resolverStat),
		claims:    make(map[string]string),
		lastNudge: make(map[string]time.Time),
	}
}

func resolverKey(r ResolverConfig) string {
	return strings.ToLower(strings.TrimSpace(r.Type)) + "|" + strings.TrimSpace(r.Address)
}

func resolverLabel(r ResolverConfig) string {
	if strings.TrimSpace(r.Name) != "" {
		return r.Name
	}
	return r.Address
}

func (r *resolverRegistry) ensureLocked(cfg ResolverConfig) *resolverStat {
	if cfg.Type == "" {
		cfg.Type = "udp"
	}
	key := resolverKey(cfg)
	st := r.stats[key]
	if st == nil {
		st = &resolverStat{}
		r.stats[key] = st
	}
	st.cfg = cfg
	return st
}

func (r *resolverRegistry) syncConfig(cfg Config) {
	r.mu.Lock()
	defer r.mu.Unlock()
	keep := make(map[string]bool)
	for _, c := range cfg.Clones {
		for _, res := range c.Resolvers {
			r.ensureLocked(res)
			keep[resolverKey(res)] = true
		}
	}
	for _, key := range r.claims {
		keep[key] = true
	}
	for key := range r.stats {
		if !keep[key] {
			delete(r.stats, key)
		}
	}
}

func (r *resolverRegistry) clearClaims() {
	r.mu.Lock()
	r.claims = make(map[string]string)
	for _, st := range r.stats {
		st.inUse = 0
	}
	r.mu.Unlock()
}

func (r *resolverRegistry) claimResolver(cloneID string, cfg ResolverConfig) {
	if cloneID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := resolverKey(cfg)
	st := r.ensureLocked(cfg)
	if old, ok := r.claims[cloneID]; ok && old == key {
		return
	}
	if old, ok := r.claims[cloneID]; ok {
		if ost := r.stats[old]; ost != nil && ost.inUse > 0 {
			ost.inUse--
		}
	}
	r.claims[cloneID] = key
	st.inUse++
}

func (r *resolverRegistry) releaseResolver(cloneID string) {
	if cloneID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.claims[cloneID]; ok {
		if st := r.stats[old]; st != nil && st.inUse > 0 {
			st.inUse--
		}
		delete(r.claims, cloneID)
	}
}

func (r *resolverRegistry) recordSuccess(cfg ResolverConfig, rtt time.Duration) {
	key := resolverKey(cfg)
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.ensureLocked(cfg)
	r.recordSuccessLocked(st, key, rtt)
}

func (r *resolverRegistry) recordSuccessByKey(key string, rtt time.Duration) {
	if key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.stats[key]
	if st == nil {
		return
	}
	r.recordSuccessLocked(st, key, rtt)
}

func (r *resolverRegistry) recordSuccessLocked(st *resolverStat, _ string, rtt time.Duration) {
	now := time.Now()
	st.outcomes = append(st.outcomes, resolverOutcome{ok: true, at: now})
	if len(st.outcomes) > resolverWindowSize {
		st.outcomes = st.outcomes[len(st.outcomes)-resolverWindowSize:]
	}
	st.successes++
	st.consecutive = 0
	st.softFailures = 0
	st.lastError = ""
	st.lastChecked = now
	st.lastOK = now
	if rtt > 0 {
		ms := float64(rtt) / float64(time.Millisecond)
		if ms < 1 {
			ms = 1
		}
		if !st.ewmaSet {
			st.ewmaRTT = ms
			st.ewmaSet = true
		} else {
			st.ewmaRTT = st.ewmaRTT*0.7 + ms*0.3
		}
	}
}

func (r *resolverRegistry) recordFailure(cfg ResolverConfig, err error, timeout bool) {
	key := resolverKey(cfg)
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.ensureLocked(cfg)
	r.recordFailureLocked(st, key, err, timeout)
}

func (r *resolverRegistry) recordFailureByKey(key string, err error, timeout bool) {
	if key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.stats[key]
	if st == nil {
		return
	}
	r.recordFailureLocked(st, key, err, timeout)
}

func (r *resolverRegistry) recordFailureLocked(st *resolverStat, _ string, err error, timeout bool) {
	now := time.Now()
	st.outcomes = append(st.outcomes, resolverOutcome{ok: false, timeout: timeout, at: now})
	if len(st.outcomes) > resolverWindowSize {
		st.outcomes = st.outcomes[len(st.outcomes)-resolverWindowSize:]
	}
	st.failures++
	if timeout {
		st.timeouts++
	}
	st.consecutive++
	if err != nil {
		st.lastError = err.Error()
	} else {
		st.lastError = "resolver probe failed"
	}
	st.lastChecked = now
}

func (r *resolverRegistry) recordSoftByKey(key string) {
	if key == "" {
		return
	}
	r.mu.Lock()
	if st := r.stats[key]; st != nil {
		if st.softFailures < 20 {
			st.softFailures++
		}
	}
	r.mu.Unlock()
}

func (r *resolverRegistry) scoreLocked(st *resolverStat, now time.Time) int64 {
	if st == nil {
		return int64(resolverUnknownScore)
	}
	var score float64
	if st.lastChecked.IsZero() && len(st.outcomes) == 0 {
		score = resolverUnknownScore
	} else {
		rtt := st.ewmaRTT
		if !st.ewmaSet || rtt <= 0 {
			rtt = resolverDefaultRTT
		}
		total, ok, timeouts := 0, 0, 0
		for _, o := range st.outcomes {
			total++
			if o.ok {
				ok++
			} else if o.timeout {
				timeouts++
			}
		}
		failRate := 0.0
		timeoutRate := 0.0
		if total > 0 {
			failRate = float64(total-ok) / float64(total)
			timeoutRate = float64(timeouts) / float64(total)
		}
		score = rtt
		score += failRate * 900
		score += timeoutRate * 600
		score += float64(st.consecutive) * 700
		score += float64(st.softFailures) * 120
		if now.Sub(st.lastChecked) > 2*time.Minute && !st.lastOK.IsZero() {
			score += 120
		}
	}
	if score < 1 {
		score = 1
	}
	return int64(score)
}

func (r *resolverRegistry) isHealthyLocked(st *resolverStat, now time.Time) bool {
	if st == nil {
		return true
	}
	if st.consecutive > 0 {
		return false
	}
	total, ok := 0, 0
	for _, o := range st.outcomes {
		total++
		if o.ok {
			ok++
		}
	}
	if total == 0 {
		return true
	}
	return float64(ok)/float64(total) >= 0.5 && now.Sub(st.lastChecked) < 10*time.Minute
}

func (r *resolverRegistry) isHealthyKey(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.stats[key]
	if st == nil {
		return true
	}
	return r.isHealthyLocked(st, time.Now())
}

func (r *resolverRegistry) scoreByKey(key string) int64 {
	if key == "" {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.stats[key]
	if st == nil {
		return 0
	}
	return r.scoreLocked(st, time.Now())
}

func (r *resolverRegistry) candidatesLocked(pool []ResolverConfig, cloneID string, now time.Time) []resolverCandidate {
	out := make([]resolverCandidate, 0, len(pool))
	currentKey := r.claims[cloneID]
	seen := make(map[string]bool, len(pool))
	for i, cand := range pool {
		key := resolverKey(cand)
		if seen[key] {
			continue
		}
		seen[key] = true
		st := r.ensureLocked(cand)
		score := r.scoreLocked(st, now)
		inUse := st.inUse
		if currentKey == key && inUse > 0 {
			inUse--
		}
		if inUse < 0 {
			inUse = 0
		}
		score += int64(inUse) * resolverLoadPenalty
		if i == 0 && st.consecutive == 0 {
			score -= resolverPreferredBonus
		}
		if score < 1 {
			score = 1
		}
		out = append(out, resolverCandidate{cfg: cand, key: key, score: score, index: i})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score == out[j].score {
			return out[i].index < out[j].index
		}
		return out[i].score < out[j].score
	})
	return out
}

type resolverCandidate struct {
	cfg   ResolverConfig
	key   string
	score int64
	index int
}

// pick chooses the best resolver from a clone pool using continuous health,
// consecutive-failure penalties and in-use load spreading.
func (r *resolverRegistry) pick(pool []ResolverConfig, cloneID string, excluded map[string]bool) *ResolverConfig {
	if len(pool) == 0 {
		return nil
	}
	var filtered []ResolverConfig
	if len(excluded) > 0 {
		for _, res := range pool {
			if !excluded[resolverKey(res)] {
				filtered = append(filtered, res)
			}
		}
	} else {
		filtered = pool
	}
	if len(filtered) == 0 {
		return nil
	}
	r.mu.Lock()
	candidates := r.candidatesLocked(filtered, cloneID, time.Now())
	r.mu.Unlock()
	if len(candidates) == 0 {
		return nil
	}
	chosen := candidates[0].cfg
	return &chosen
}

// pickForConnect optionally races a short probe of the top few candidates so
// the first usable path is selected immediately instead of waiting for a full
// DNS-tunnel handshake to fail over a throttled resolver.
func (r *resolverRegistry) pickForConnect(ctx context.Context, e *Engine, pool []ResolverConfig, cloneID string) *ResolverConfig {
	if len(pool) == 0 {
		return nil
	}
	r.mu.Lock()
	candidates := r.candidatesLocked(pool, cloneID, time.Now())
	r.mu.Unlock()
	if len(candidates) == 0 {
		return nil
	}
	cfg := e.config()
	if !cfg.ProbeOnConnect || len(candidates) == 1 {
		chosen := candidates[0].cfg
		return &chosen
	}
	if ctx == nil {
		ctx = context.Background()
	}
	limit := len(candidates)
	if limit > 3 {
		limit = 3
	}
	timeout := resolverConnectProbeMax
	if secs := cfg.ConnectTimeoutSec; secs > 0 {
		if d := time.Duration(secs) * time.Second / 3; d < timeout {
			timeout = d
		}
	}
	if timeout < 1200*time.Millisecond {
		timeout = 1200 * time.Millisecond
	}
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type outcome struct {
		cfg ResolverConfig
		err error
	}
	ch := make(chan outcome, limit)
	for i := 0; i < limit; i++ {
		cand := candidates[i].cfg
		go func(cand ResolverConfig) {
			pctx, pcancel := context.WithTimeout(probeCtx, timeout)
			start := time.Now()
			err := resolverProbe(pctx, e, cand, timeout)
			pcancel()
			if err != nil {
				// A probe cancelled because another candidate won must not
				// count as a resolver failure.
				if probeCtx.Err() != nil {
					ch <- outcome{cfg: cand, err: context.Canceled}
					return
				}
				r.recordFailure(cand, err, isTimeoutError(err))
				ch <- outcome{cfg: cand, err: err}
				return
			}
			r.recordSuccess(cand, time.Since(start))
			ch <- outcome{cfg: cand, err: nil}
		}(cand)
	}
	var failed int
	for i := 0; i < limit; i++ {
		select {
		case <-ctx.Done():
			chosen := candidates[0].cfg
			return &chosen
		case res := <-ch:
			if res.err == nil {
				chosen := res.cfg
				return &chosen
			}
			failed++
		}
	}
	_ = failed
	chosen := candidates[0].cfg
	return &chosen
}

func (r *resolverRegistry) shouldProbe(cfg ResolverConfig, minInterval time.Duration) bool {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.ensureLocked(cfg)
	if !st.lastProbe.IsZero() && now.Sub(st.lastProbe) < minInterval {
		return false
	}
	st.lastProbe = now
	return true
}

func (r *resolverRegistry) hasDegraded() bool {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, st := range r.stats {
		if st.consecutive > 0 || !r.isHealthyLocked(st, now) {
			return true
		}
	}
	return false
}

func (r *resolverRegistry) allowNudge(cloneID string, window time.Duration) bool {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if last, ok := r.lastNudge[cloneID]; ok && now.Sub(last) < window {
		return false
	}
	r.lastNudge[cloneID] = now
	return true
}

func (r *resolverRegistry) hasBetterAlternative(pool []ResolverConfig, currentKey string) bool {
	if len(pool) <= 1 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	currentSt := r.stats[currentKey]
	if currentSt == nil {
		return false
	}
	currentScore := r.scoreLocked(currentSt, now)
	bestOther := int64(1<<62)
	for _, cand := range pool {
		key := resolverKey(cand)
		if key == currentKey {
			continue
		}
		st := r.ensureLocked(cand)
		if st.consecutive > 0 && r.scoreLocked(st, now) > currentScore {
			continue
		}
		sc := r.scoreLocked(st, now)
		if sc < bestOther {
			bestOther = sc
		}
	}
	return bestOther != int64(1<<62) && bestOther+80 < currentScore
}

func (r *resolverRegistry) snapshot(cfg Config) []ResolverSnapshot {
	unique := uniqueResolversForConfig(cfg)
	out := make([]ResolverSnapshot, 0, len(unique))
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, res := range unique {
		st := r.ensureLocked(res)
		score := r.scoreLocked(st, now)
		total, ok, timeouts := 0, 0, 0
		for _, o := range st.outcomes {
			total++
			if o.ok {
				ok++
			} else if o.timeout {
				timeouts++
			}
		}
		successRate := 0.0
		if total > 0 {
			successRate = float64(ok) / float64(total)
		}
		rttMs := int64(0)
		if st.ewmaSet {
			rttMs = int64(st.ewmaRTT)
		}
		healthy := r.isHealthyLocked(st, now)
		if st.consecutive > 0 {
			healthy = false
		}
		lastChecked := int64(0)
		if !st.lastChecked.IsZero() {
			lastChecked = st.lastChecked.UnixMilli()
		}
		lastOK := int64(0)
		if !st.lastOK.IsZero() {
			lastOK = st.lastOK.UnixMilli()
		}
		out = append(out, ResolverSnapshot{
			ID:                  res.ID,
			Name:                res.Name,
			Address:             res.Address,
			Type:                res.Type,
			Key:                 resolverKey(res),
			Score:               score,
			RTTMs:               rttMs,
			Healthy:             healthy,
			SuccessRate:         successRate,
			Successes:           st.successes,
			Failures:            st.failures,
			Timeouts:            st.timeouts,
			SoftFailures:        st.softFailures,
			ConsecutiveFailures: st.consecutive,
			InUse:               st.inUse,
			LastError:           st.lastError,
			LastCheckedMs:       lastChecked,
			LastOKMs:            lastOK,
		})
	}
	return out
}

func uniqueResolversForConfig(cfg Config) []ResolverConfig {
	seen := make(map[string]bool)
	out := make([]ResolverConfig, 0)
	for _, c := range cfg.Clones {
		for _, res := range c.Resolvers {
			key := resolverKey(res)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, res)
		}
	}
	return out
}

func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "timeout") || strings.Contains(text, "timed out")
}

// onResolverProbed nudges clones away from a degraded active resolver and
// wakes non-healthy clones when a fallback resolver recovers. Healthy clones
// on healthy resolvers are never torn down by background probing.
func (e *Engine) onResolverProbed(res ResolverConfig, ok bool) {
	key := resolverKey(res)
	clones := e.cloneList()
	for _, c := range clones {
		c.mu.RLock()
		sess := c.sess
		state := c.state
		c.mu.RUnlock()
		if !clonePoolContains(c.cfg.Resolvers, key) {
			continue
		}
		if sess == nil {
			if ok && state != StateDisabled && state != StateStopped && e.resolvers.allowNudge(c.cfg.ID, 45*time.Second) {
				c.triggerReconnect()
			}
			continue
		}
		if sess.resolverKey != key {
			continue
		}
		if ok {
			continue
		}
		if state != StateHealthy && state != StateDegraded {
			continue
		}
		if e.resolvers.hasBetterAlternative(c.cfg.Resolvers, key) && e.resolvers.allowNudge(c.cfg.ID, 20*time.Second) {
			c.logf("warn", "resolver %s probe failed; rotating towards a healthier fallback", resolverLabel(res))
			c.triggerReconnect()
		}
	}
}

func clonePoolContains(pool []ResolverConfig, key string) bool {
	for _, res := range pool {
		if resolverKey(res) == key {
			return true
		}
	}
	return false
}

func (e *Engine) resolverProbeLoop(ctx context.Context) {
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			e.probeConfiguredResolvers(ctx)
			interval := resolverProbeInterval
			if e.resolvers.hasDegraded() {
				interval = resolverDegradedProbeInt
			}
			timer.Reset(interval)
		}
	}
}

func (e *Engine) probeConfiguredResolvers(ctx context.Context) {
	cfg := e.config()
	resolvers := uniqueResolversForConfig(cfg)
	if len(resolvers) == 0 {
		return
	}
	minGap := resolverProbeMinGap
	if e.resolvers.hasDegraded() {
		minGap = 3 * time.Second
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, res := range resolvers {
		if ctx.Err() != nil {
			break
		}
		if !e.resolvers.shouldProbe(res, minGap) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(res ResolverConfig) {
			defer wg.Done()
			defer func() { <-sem }()
			pctx, cancel := context.WithTimeout(ctx, resolverProbeTimeout)
			start := time.Now()
			err := resolverProbe(pctx, e, res, resolverProbeTimeout)
			cancel()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				e.resolvers.recordFailure(res, err, isTimeoutError(err))
				e.onResolverProbed(res, false)
				return
			}
			e.resolvers.recordSuccess(res, time.Since(start))
			e.onResolverProbed(res, true)
		}(res)
	}
	wg.Wait()
}
