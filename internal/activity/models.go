// Package activity is the log of tool calls: what every connection did, and
// how often, which the rate limit reads.
package activity

import (
	"encoding/json"
	"regexp"
	"time"
)

// ToolCall is one entry of the activity log.
type ToolCall struct {
	ID           int64           `json:"id"`
	CalledAt     time.Time       `json:"calledAt"`
	ConnectionID string          `json:"connectionId"`
	AdminEmail   string          `json:"adminEmail"`
	ClientID     string          `json:"clientId"`
	Tool         string          `json:"tool"`
	Kind         string          `json:"kind"`
	Live         bool            `json:"live"`
	Inputs       json.RawMessage `json:"inputs"`
	Outcome      string          `json:"outcome"`
	Message      string          `json:"message"`
	DurationMS   int             `json:"durationMs"`
	TraceID      string          `json:"traceId"`
}

// Tool call outcomes.
const (
	OutcomeOK          = "ok"
	OutcomeError       = "error"
	OutcomeRefused     = "refused"
	OutcomeRateLimited = "rate_limited"
)

// longDigits are standalone runs of 8 or more digits: bank account numbers
// and the like. Digits joined to letters, as in the Vmedis drug code
// OBT2208220005, are codes, not account numbers, and stay readable.
var longDigits = regexp.MustCompile(`\b\d{8,}\b`)

// MaskInputs masks every standalone run of 8 or more digits but its last 4,
// e.g. an account number 1234567890 becomes ******7890.
func MaskInputs(inputs json.RawMessage) json.RawMessage {
	if len(inputs) == 0 {
		return json.RawMessage(`{}`)
	}
	return longDigits.ReplaceAllFunc(inputs, func(b []byte) []byte {
		out := make([]byte, len(b))
		for i := range b {
			if i < len(b)-4 {
				out[i] = '*'
			} else {
				out[i] = b[i]
			}
		}
		return out
	})
}
