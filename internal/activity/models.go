// Package activity is the log of tool calls: what every connection did, and
// how often, which the rate limit reads.
package activity

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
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

// hiddenInputs are input fields never kept in the log: patients' names,
// and account numbers, of any length, but their last 4 digits.
var hiddenInputs = map[string]bool{"patientName": true, "accountNumber": true}

// MaskInputs masks every standalone run of 8 or more digits but its last 4,
// e.g. an account number 1234567890 becomes ******7890, and hides
// hiddenInputs at any depth.
func MaskInputs(inputs json.RawMessage) json.RawMessage {
	if len(inputs) == 0 {
		return json.RawMessage(`{}`)
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(inputs))
	dec.UseNumber()
	if dec.Decode(&v) == nil {
		if b, err := json.Marshal(hide(v)); err == nil {
			inputs = b
		}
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

func hide(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			switch {
			case k == "patientName":
				t[k] = "(hidden)"
			case hiddenInputs[k]:
				if s, ok := val.(string); ok && len(s) > 4 {
					t[k] = strings.Repeat("*", len(s)-4) + s[len(s)-4:]
				}
			default:
				t[k] = hide(val)
			}
		}
	case []any:
		for i := range t {
			t[i] = hide(t[i])
		}
	}
	return v
}
