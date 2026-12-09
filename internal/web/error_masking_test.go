package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/i18n"
)

func TestHandleServiceErrorMasksInternalErrors(t *testing.T) {
	h := &handler{
		d: Deps{
			Config: config.Config{DefaultLocale: "en-US"},
		},
	}

	req := httptest.NewRequest(http.MethodGet, "/websites/00000000-0000-0000-0000-000000000001/events", nil)
	rr := httptest.NewRecorder()
	wrappedDialErr := fmt.Errorf("store query: %w", errors.New("dial tcp 10.0.0.5:5432: connect: connection refused"))

	h.handleServiceError(rr, req, domain.Principal{}, wrappedDialErr)

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("handleServiceError status = %d, want 500", rr.Code)
	}
	body := rr.Body.String()
	if strings.Contains(body, "dial tcp") || strings.Contains(body, "5432") || strings.Contains(body, "connection refused") {
		t.Fatalf("handleServiceError leaked internal error details: %q", body)
	}
	if strings.TrimSpace(body) != "internal server error" {
		t.Fatalf("handleServiceError body = %q, want %q", body, "internal server error")
	}
}

func TestFriendlyServiceErr(t *testing.T) {
	loc := "en-US"
	if got := friendlyServiceErr(loc, errors.New("dial tcp 10.0.0.5:5432: connect: connection refused")); got != "internal server error" {
		t.Fatalf("friendlyServiceErr(500) = %q, want %q", got, "internal server error")
	}
	if got := friendlyServiceErr(loc, domain.ErrForbidden); got != i18n.T(loc, "err.forbidden") {
		t.Fatalf("friendlyServiceErr(ErrForbidden) = %q", got)
	}
	if got := friendlyServiceErr(loc, domain.ErrNotFound); got != i18n.T(loc, "err.notFoundMessage") {
		t.Fatalf("friendlyServiceErr(ErrNotFound) = %q", got)
	}
	if got := friendlyServiceErr(loc, domain.ErrValidation); got != i18n.T(loc, "err.validation") {
		t.Fatalf("friendlyServiceErr(ErrValidation) = %q", got)
	}
	if got := friendlyServiceErr(loc, domain.ErrUnauthorized); got != domain.ErrUnauthorized.Error() {
		t.Fatalf("friendlyServiceErr(ErrUnauthorized) = %q", got)
	}
	conflictErr := fmt.Errorf("%w: duplicate name", domain.ErrConflict)
	if got := friendlyServiceErr(loc, conflictErr); got != conflictErr.Error() {
		t.Fatalf("friendlyServiceErr(ErrConflict) = %q", got)
	}
}

func TestParsePositiveIntParamClamp(t *testing.T) {
	tests := []struct {
		raw      string
		fallback int
		want     int
	}{
		{"1", 1, 1},
		{"42", 1, 42},
		{"100000", 1, 100000},
		{"999999999999", 1, maxSSRPage},
		{"99999999999999999999999999", 1, maxSSRPage},
		{"0", 1, 1},
		{"-5", 1, 1},
		{"abc", 1, 1},
		{"", 1, 1},
	}
	for _, tc := range tests {
		if got := parsePositiveIntParam(tc.raw, tc.fallback); got != tc.want {
			t.Errorf("parsePositiveIntParam(%q, %d) = %d, want %d", tc.raw, tc.fallback, got, tc.want)
		}
	}
}
