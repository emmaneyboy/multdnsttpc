package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

var levelValues = map[string]int{
	"debug": 0,
	"info":  1,
	"warn":  2,
	"error": 3,
}

// LogEntry is one line of the in-memory log ring exposed to Kotlin.
type LogEntry struct {
	T     int64  `json:"t"`
	Level string `json:"level"`
	Scope string `json:"scope"`
	Msg   string `json:"msg"`
}

// logRing is a bounded ring buffer. Kotlin drains it on every telemetry tick,
// so the ring never grows without bound even at debug level.
type logRing struct {
	mu      sync.Mutex
	buf     []LogEntry
	max     int
	min     int
	level   string
	dropped int64
}

func newLogRing(max int, level string) *logRing {
	if max <= 0 {
		max = 800
	}
	l := &logRing{buf: make([]LogEntry, 0, max), max: max}
	l.setLevel(level)
	return l
}

func (l *logRing) setLevel(level string) {
	level = normalizeLevel(level)
	l.mu.Lock()
	l.level = level
	l.min = levelValues[level]
	l.mu.Unlock()
}

func (l *logRing) add(level, scope, msg string) {
	level = normalizeLevel(level)
	value, ok := levelValues[level]
	if !ok {
		value = 1
	}
	l.mu.Lock()
	if value < l.min {
		l.mu.Unlock()
		return
	}
	if len(l.buf) == l.max {
		copy(l.buf, l.buf[1:])
		l.buf[len(l.buf)-1] = LogEntry{}
		l.buf = l.buf[:l.max-1]
	}
	l.buf = append(l.buf, LogEntry{
		T:     time.Now().UnixMilli(),
		Level: level,
		Scope: scope,
		Msg:   msg,
	})
	l.mu.Unlock()
}

func (l *logRing) debugf(scope, format string, args ...any) {
	l.add("debug", scope, fmt.Sprintf(format, args...))
}

func (l *logRing) infof(scope, format string, args ...any) {
	l.add("info", scope, fmt.Sprintf(format, args...))
}

func (l *logRing) warnf(scope, format string, args ...any) {
	l.add("warn", scope, fmt.Sprintf(format, args...))
}

func (l *logRing) errorf(scope, format string, args ...any) {
	l.add("error", scope, fmt.Sprintf(format, args...))
}

func (l *logRing) drain() []LogEntry {
	l.mu.Lock()
	out := l.buf
	l.buf = make([]LogEntry, 0, l.max)
	l.mu.Unlock()
	if out == nil {
		return []LogEntry{}
	}
	return out
}

func (l *logRing) lines(limit int, minLevel string) []LogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]LogEntry, 0, len(l.buf))
	min := levelValues[normalizeLevel(minLevel)]
	for _, e := range l.buf {
		if levelValues[e.Level] >= min {
			out = append(out, e)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func mustJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return `{"error":` + quoteJSON(err.Error()) + `}`
	}
	return string(data)
}

func quoteJSON(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

func scopeFor(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "engine"
	}
	return "clone:" + name
}
