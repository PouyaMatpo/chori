package xraywrap

import (
	"sync"
	"time"

	xraylog "github.com/xtls/xray-core/common/log"
)

const maxCapturedLogs = 100

// LogEntry holds a single captured Xray runtime diagnostic message.
type LogEntry struct {
	TimestampMs int64  `json:"timestampMs"`
	Severity    string `json:"severity"`
	Message     string `json:"message"`
}

type ringLogHandler struct {
	mu      sync.Mutex
	entries []LogEntry
}

var diagnosticLogs = &ringLogHandler{
	entries: make([]LogEntry, 0, maxCapturedLogs),
}

func (h *ringLogHandler) Handle(msg xraylog.Message) {
	gm, ok := msg.(*xraylog.GeneralMessage)
	if !ok || gm == nil || gm.Severity > xraylog.Severity_Warning {
		return
	}
	entry := LogEntry{
		TimestampMs: time.Now().UnixMilli(),
		Severity:    gm.Severity.String(),
		Message:     gm.String(),
	}
	h.mu.Lock()
	if len(h.entries) >= maxCapturedLogs {
		copy(h.entries, h.entries[1:])
		h.entries[len(h.entries)-1] = entry
	} else {
		h.entries = append(h.entries, entry)
	}
	h.mu.Unlock()
}

func registerDiagnosticLogHandler() {
	xraylog.RegisterHandler(diagnosticLogs)
}

// RecentXrayLogs returns a copy of the most recent captured Xray warning/error messages.
func RecentXrayLogs() []LogEntry {
	diagnosticLogs.mu.Lock()
	defer diagnosticLogs.mu.Unlock()
	out := make([]LogEntry, len(diagnosticLogs.entries))
	copy(out, diagnosticLogs.entries)
	return out
}
