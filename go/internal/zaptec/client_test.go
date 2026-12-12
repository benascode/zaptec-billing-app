package zaptec

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestArchivedSessions(t *testing.T) {
	logins := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			if err := r.ParseForm(); err != nil || r.PostForm.Get("grant_type") != "password" || r.PostForm.Get("password") != "pw" {
				http.Error(w, "bad login", http.StatusUnauthorized)
				return
			}
			logins++
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok", "expires_in": 3600})
		case "/api/sessions/archived":
			q := r.URL.Query()
			if r.Header.Get("Authorization") != "Bearer tok" || q.Get("InstallationId") != "inst" || q.Get("PageSize") != "200" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			switch q.Get("Cursor") {
			case "":
				_ = json.NewEncoder(w).Encode(map[string]any{"hasMore": true, "cursor": "c1", "sessions": []map[string]any{{
					"id": "s0", "authorizedUser": map[string]any{"id": "u1", "email": " a@example.com ", "fullName": "Anna"},
					"startDateTime": "2026-11-03T18:00:00.123", "endDateTime": "2026-11-03T21:30:00Z", "energy": 12.3456789,
					"installationId": "inst-api", "installationName": " Tiefgarage Nord ",
				}}})
			case "c1":
				_ = json.NewEncoder(w).Encode(map[string]any{"hasMore": false, "cursor": nil, "sessions": []map[string]any{
					{"id": "s1", "startDateTime": "2026-11-04T08:00:00Z", "endDateTime": nil, "recognizedDateTime": "2026-11-04T09:00:00Z", "energy": 0.5},
					{"id": "s2", "startDateTime": "2026-11-04T08:00:00Z", "replacedBySessionId": "s3"},
				}})
			default:
				http.Error(w, "bad cursor", http.StatusBadRequest)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Username: "u", Password: "pw"}
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	got, err := c.ArchivedSessions(context.Background(), "inst", from, from.AddDate(0, 1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d sessions", len(got))
	}
	s := got[0]
	if s.ID != "s0" || s.UserEmail != "a@example.com" || s.EnergyText != "12.3456789" || s.Invalid ||
		!s.EndedAt.Equal(time.Date(2026, 11, 3, 21, 30, 0, 0, time.UTC)) || s.StartedAt.Hour() != 18 {
		t.Errorf("session %+v", s)
	}
	if s.InstallationID != "inst-api" || s.InstallationName != "Tiefgarage Nord" {
		t.Errorf("installation %q %q", s.InstallationID, s.InstallationName)
	}
	if got[1].EndedAt.Hour() != 9 || got[1].UserID != "" || got[1].InstallationID != "inst" {
		t.Errorf("session without end time: %+v", got[1])
	}
	if !got[2].Invalid {
		t.Error("voided session not marked invalid")
	}
	// The token is reused.
	if _, err := c.ArchivedSessions(context.Background(), "inst", from, from); err != nil {
		t.Fatal(err)
	}
	if logins != 1 {
		t.Errorf("%d logins", logins)
	}
}

func TestLoginFailureDoesNotLeakPassword(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"invalid_grant","password":"very-secret"}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Username: "u", Password: "very-secret"}
	_, err := c.ArchivedSessions(context.Background(), "inst", time.Now(), time.Now())
	if err == nil {
		t.Fatal("no error")
	}
	if got := err.Error(); got == "" || strings.Contains(got, "very-secret") {
		t.Errorf("error %q", got)
	}
}
