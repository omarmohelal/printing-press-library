// Copyright 2026 Damien Stevens and contributors. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mvanhorn/printing-press-library/library/productivity/granola/internal/granola"
)

// A failed panel request must not read as a meeting without the panel, and a
// stored summary must not be labelled with a panel that was never read.

// fakeGranolaAPI answers every HTTP request with one status and body. No
// request leaves the process.
type fakeGranolaAPI struct {
	status int
	body   string
}

func (f *fakeGranolaAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: f.status,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(f.body)),
		Request:    r,
	}, nil
}

// newPanelFixture seeds one meeting with an attendee and a folder, and routes
// HTTP traffic to a fake API. An empty token means there is no session.
func newPanelFixture(t *testing.T, token string, status int, body string) {
	t.Helper()
	db := newGranolaFixture(t)
	home := t.TempDir()
	t.Setenv("GRANOLA_API_KEY", "")
	t.Setenv("GRANOLA_WORKOS_TOKEN", token)
	t.Setenv("GRANOLA_WORKOS_REFRESH", "")
	t.Setenv("GRANOLA_SUPPORT_DIR", filepath.Join(home, "support"))
	t.Setenv("GRANOLA_CLI_SESSION_PATH", filepath.Join(home, "session.json"))
	t.Setenv("XDG_DATA_HOME", "")
	granola.ResetTokenCache()
	t.Cleanup(granola.ResetTokenCache)

	seedStore(t, db, "meet-1", "Discovery Call", []fixtureSeg{
		{source: "microphone", text: "hello", startMs: 1_700_000_000_000, endMs: 1_700_000_005_000},
	})
	ctx := context.Background()
	s, err := openGranolaStoreAt(ctx, db)
	if err != nil {
		t.Fatalf("openGranolaStoreAt: %v", err)
	}
	defer s.Close()
	for _, q := range []string{
		`UPDATE meetings SET notes_markdown = 'my notes' WHERE id = 'meet-1'`,
		`INSERT INTO attendees(meeting_id,email,name) VALUES ('meet-1','alice@example.com','Alice')`,
		`INSERT INTO folders(id,title) VALUES ('folder-1','Sales')`,
		`INSERT INTO folder_memberships(folder_id,meeting_id) VALUES ('folder-1','meet-1')`,
	} {
		if _, err := s.DB().ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	orig := http.DefaultTransport
	http.DefaultTransport = &fakeGranolaAPI{status: status, body: body}
	t.Cleanup(func() { http.DefaultTransport = orig })
}

func TestRecipeCoverage_FailedLookupIsNotAMissingPanel(t *testing.T) {
	newPanelFixture(t, "test-token", http.StatusInternalServerError, `{"error":"boom"}`)

	out, errOut, err := runCLISplit(t, "recipes", "coverage", "discovery")
	if err == nil {
		t.Fatalf("coverage succeeded after a failed lookup (out=%q)", out)
	}
	if got := ExitCode(err); got != 5 {
		t.Errorf("exit code = %d, want 5 (%v)", got, err)
	}
	if strings.Contains(out, "missing_recipe") {
		t.Errorf("failed lookup reported as a missing panel: %q (stderr=%q)", out, errOut)
	}
	if !strings.Contains(out, `"error"`) || !strings.Contains(out, "meet-1") {
		t.Errorf("failed meeting not reported: %q", out)
	}
}

func TestRecipeCoverage_StopsWithoutUsableSession(t *testing.T) {
	for _, tc := range []struct {
		name  string
		token string
	}{
		{name: "no session", token: ""},
		{name: "expired session", token: "expired-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newPanelFixture(t, tc.token, http.StatusUnauthorized, `{"error":"unauthorized"}`)

			out, _, err := runCLISplit(t, "recipes", "coverage", "discovery")
			if err == nil {
				t.Fatalf("coverage succeeded without a session (out=%q)", out)
			}
			if got := ExitCode(err); got != 4 {
				t.Errorf("exit code = %d, want 4 (%v)", got, err)
			}
			if out != "" {
				t.Errorf("meetings reported without a session: %q", out)
			}
		})
	}
}

func TestRecipeCoverage_MissingPanelStillListed(t *testing.T) {
	newPanelFixture(t, "test-token", http.StatusOK, `[]`)

	out, _, err := runCLISplit(t, "recipes", "coverage", "discovery")
	if err != nil {
		t.Fatalf("coverage: %v", err)
	}
	if !strings.Contains(out, `"missing_recipe":"discovery"`) {
		t.Errorf("meeting without the panel not listed: %q", out)
	}
}

func TestAttendeeBrief_DoesNotLabelStoredSummaryWithUnreadPanel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		used   string
		failed bool
	}{
		{name: "lookup failed", status: http.StatusInternalServerError, body: `{}`, used: `"panel_template_used":""`, failed: true},
		{name: "panel absent", status: http.StatusOK, body: `[]`, used: `"panel_template_used":""`, failed: true},
		{name: "panel read", status: http.StatusOK, body: `[{"slug":"discovery","markdown_output":"live text"}]`, used: `"panel_template_used":"discovery"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newPanelFixture(t, "test-token", tc.status, tc.body)

			out, _, err := runCLISplit(t, "attendee", "brief", "alice@example.com", "--panel", "discovery")
			if err != nil {
				t.Fatalf("attendee brief: %v", err)
			}
			if !strings.Contains(out, tc.used) {
				t.Errorf("want %s in %q", tc.used, out)
			}
			if got := strings.Contains(out, `"panel_error"`); got != tc.failed {
				t.Errorf("panel_error present = %v, want %v: %q", got, tc.failed, out)
			}
		})
	}
}

func TestFolderStream_SaysWhenPanelLookupFailed(t *testing.T) {
	newPanelFixture(t, "test-token", http.StatusInternalServerError, `{}`)

	out, _, err := runCLISplit(t, "folder", "stream", "Sales", "--panel", "discovery")
	if err != nil {
		t.Fatalf("folder stream: %v", err)
	}
	if !strings.Contains(out, `"panel_error":"live panel lookup failed`) {
		t.Errorf("failed lookup not reported: %q", out)
	}
}
