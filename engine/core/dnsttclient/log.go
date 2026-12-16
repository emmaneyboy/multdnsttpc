package dnsttclient

// LogFunc receives transport log lines. level is one of "debug", "info",
// "warn" or "error". A nil LogFunc discards logs.
type LogFunc func(level, format string, args ...any)

func emit(f LogFunc, level, format string, args ...any) {
	if f != nil {
		f(level, format, args...)
	}
}
