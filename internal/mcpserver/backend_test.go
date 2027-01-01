package mcpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// An unconfirmed change keeps the service's message for a tool to show, but
// doesn't say it by itself: it may repeat the request, and the text is logged.
func TestUnknownOutcomeDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusGatewayTimeout)
		_, _ = w.Write([]byte(`{"status":"unknown","error":"halaman tidak ditemukan"}`))
	}))
	defer srv.Close()

	_, err := NewWriter("test service", srv.URL, "test.Writer.Send", time.Second).
		Send(context.Background(), Caller{Email: "admin@example.com"}, http.MethodPost, "/x", nil, nil, nil, nil)
	var unknown ErrUnknownOutcome
	if !errors.As(err, &unknown) || unknown.Detail != "halaman tidak ditemukan" {
		t.Fatalf("got %#v", err)
	}
	if strings.Contains(UserMessage(err), unknown.Detail) {
		t.Errorf("says the detail unasked: %s", UserMessage(err))
	}
	unknown.Reason = unknown.Detail
	if !strings.Contains(unknown.Error(), unknown.Detail) {
		t.Errorf("doesn't say the reason: %s", unknown.Error())
	}
}
