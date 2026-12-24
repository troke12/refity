package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealth(t *testing.T) {
	for _, tc := range []struct {
		db   error
		down bool
		code int
		body string
	}{
		{nil, false, http.StatusOK, `{"status":"ok","storage":"ok"}`},
		{nil, true, http.StatusOK, `{"status":"ok","storage":"unavailable"}`},
		{errors.New("x"), false, http.StatusServiceUnavailable, `{"status":"database unavailable","storage":"ok"}`},
	} {
		rec := httptest.NewRecorder()
		healthHandler(func() error { return tc.db }, func() bool { return tc.down })(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != tc.code || got != tc.body {
			t.Errorf("%+v: %d %s", tc, rec.Code, got)
		}
	}
}
