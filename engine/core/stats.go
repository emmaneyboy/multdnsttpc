package core

// CloneSnapshot is the per-clone telemetry row.
type CloneSnapshot struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	ProfileID     string  `json:"profileId"`
	Domain        string  `json:"domain"`
	State         string  `json:"state"`
	Enabled       bool    `json:"enabled"`
	Priority      int     `json:"priority"`
	Weight        int     `json:"weight"`
	Resolver      string  `json:"resolver"`
	ResolverKey   string  `json:"resolverKey"`
	LatencyMs     int64   `json:"latencyMs"`
	TxBytes       int64   `json:"txBytes"`
	RxBytes       int64   `json:"rxBytes"`
	TxBps         float64 `json:"txBps"`
	RxBps         float64 `json:"rxBps"`
	ActiveConns   int64   `json:"activeConns"`
	TotalConns    int64   `json:"totalConns"`
	Failures      int     `json:"failures"`
	SoftFailures  int     `json:"softFailures"`
	Score         int64   `json:"score"`
	ResolverScore int64   `json:"resolverScore"`
	LastError     string  `json:"lastError"`
	UptimeMs      int64   `json:"uptimeMs"`
}

// ResolverSnapshot is the continuous per-resolver health row.
type ResolverSnapshot struct {
	ID                  string  `json:"id"`
	Name                string  `json:"name"`
	Address             string  `json:"address"`
	Type                string  `json:"type"`
	Key                 string  `json:"key"`
	Score               int64   `json:"score"`
	RTTMs               int64   `json:"rttMs"`
	Healthy             bool    `json:"healthy"`
	SuccessRate         float64 `json:"successRate"`
	Successes           int64   `json:"successes"`
	Failures            int64   `json:"failures"`
	Timeouts            int64   `json:"timeouts"`
	SoftFailures        int     `json:"softFailures"`
	ConsecutiveFailures int     `json:"consecutiveFailures"`
	InUse               int     `json:"inUse"`
	LastError           string  `json:"lastError"`
	LastCheckedMs       int64   `json:"lastCheckedMs"`
	LastOKMs            int64   `json:"lastOkMs"`
}

// ShareSnapshot reports the effective local/LAN listener state.
type ShareSnapshot struct {
	Enabled     bool   `json:"enabled"`
	Active      bool   `json:"active"`
	Bind        string `json:"bind"`
	SocksAddr   string `json:"socksAddr"`
	SocksPort   int    `json:"socksPort"`
	HttpAddr    string `json:"httpAddr"`
	HttpPort    int    `json:"httpPort"`
	HttpRunning bool   `json:"httpRunning"`
	AuthMode    string `json:"authMode"`
	HasAuth     bool   `json:"hasAuth"`
}

// UdpGwSnapshot is the sticky UDP gateway status.
type UdpGwSnapshot struct {
	Enabled           bool   `json:"enabled"`
	Health            string `json:"health"` // healthy | degraded | unavailable | disabled
	PinnedCloneID     string `json:"pinnedCloneId"`
	PinnedCloneName   string `json:"pinnedCloneName"`
	PinnedCloneState  string `json:"pinnedCloneState"`
	Datagrams         int64  `json:"datagrams"`
	Failovers         int64  `json:"failovers"`
	ActiveSessions    int    `json:"activeSessions"`
	LocalAddr         string `json:"localAddr"`
	LastError         string `json:"lastError"`
	PinnedSinceMs     int64  `json:"pinnedSinceMs"`
}

// Snapshot is the complete telemetry document polled by the UI.
type Snapshot struct {
	Running      bool               `json:"running"`
	Version      string             `json:"version"`
	StartedAtMs  int64              `json:"startedAtMs"`
	Strategy     string             `json:"strategy"`
	SocksAddr    string             `json:"socksAddr"`
	Share        ShareSnapshot      `json:"share"`
	Healthy      int                `json:"healthy"`
	Active       int                `json:"active"`
	Total        int                `json:"total"`
	TotalTxBytes int64              `json:"totalTxBytes"`
	TotalRxBytes int64              `json:"totalRxBytes"`
	TxBps        float64            `json:"txBps"`
	RxBps        float64            `json:"rxBps"`
	ActiveConns  int64              `json:"activeConns"`
	TotalConns   int64              `json:"totalConns"`
	UdpGw        UdpGwSnapshot      `json:"udpgw"`
	Clones       []CloneSnapshot    `json:"clones"`
	Resolvers    []ResolverSnapshot `json:"resolvers"`
}
