package core

// CloneSnapshot is the per-clone telemetry row.
type CloneSnapshot struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	ProfileID   string  `json:"profileId"`
	Domain      string  `json:"domain"`
	State       string  `json:"state"`
	Enabled     bool    `json:"enabled"`
	Priority    int     `json:"priority"`
	Weight      int     `json:"weight"`
	Resolver    string  `json:"resolver"`
	LatencyMs   int64   `json:"latencyMs"`
	TxBytes     int64   `json:"txBytes"`
	RxBytes     int64   `json:"rxBytes"`
	TxBps       float64 `json:"txBps"`
	RxBps       float64 `json:"rxBps"`
	ActiveConns int64   `json:"activeConns"`
	TotalConns  int64   `json:"totalConns"`
	Failures    int     `json:"failures"`
	LastError   string  `json:"lastError"`
	UptimeMs    int64   `json:"uptimeMs"`
}

// UdpGwSnapshot is the sticky UDP gateway status.
type UdpGwSnapshot struct {
	Enabled         bool   `json:"enabled"`
	PinnedCloneID   string `json:"pinnedCloneId"`
	PinnedCloneName string `json:"pinnedCloneName"`
	Datagrams       int64  `json:"datagrams"`
	Failovers       int64  `json:"failovers"`
	ActiveSessions  int    `json:"activeSessions"`
	LocalAddr       string `json:"localAddr"`
	LastError       string `json:"lastError"`
}

// Snapshot is the complete telemetry document polled by Kotlin.
type Snapshot struct {
	Running      bool            `json:"running"`
	Version      string          `json:"version"`
	StartedAtMs  int64           `json:"startedAtMs"`
	Strategy     string          `json:"strategy"`
	SocksAddr    string          `json:"socksAddr"`
	Healthy      int             `json:"healthy"`
	Active       int             `json:"active"`
	Total        int             `json:"total"`
	TotalTxBytes int64           `json:"totalTxBytes"`
	TotalRxBytes int64           `json:"totalRxBytes"`
	TxBps        float64         `json:"txBps"`
	RxBps        float64         `json:"rxBps"`
	ActiveConns  int64           `json:"activeConns"`
	TotalConns   int64           `json:"totalConns"`
	UdpGw        UdpGwSnapshot   `json:"udpgw"`
	Clones       []CloneSnapshot `json:"clones"`
}
