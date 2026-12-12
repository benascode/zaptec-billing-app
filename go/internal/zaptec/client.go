// Package zaptec reads the completed charging sessions of an installation
// from the Zaptec cloud API (https://api.zaptec.com, GET
// /api/sessions/archived; the older /api/chargehistory is removed on
// 1 January 2027). The user needs the owner role on the installation.
package zaptec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the Zaptec cloud API.
const DefaultBaseURL = "https://api.zaptec.com"

const pageSize = 200 // API maximum

// Client talks to the Zaptec API with an OAuth password grant.
type Client struct {
	BaseURL   string
	Username  string
	Password  string
	UserAgent string
	HTTP      *http.Client

	token   string
	expires time.Time
}

// Session is one finished charging session from /api/sessions/archived.
type Session struct {
	ID        string
	UserID    string
	UserEmail string
	UserName  string
	ChargerID string
	DeviceID  string
	// InstallationID is the installation the session was asked for (the
	// API's value if it sends one); InstallationName is shown on invoices.
	InstallationID   string
	InstallationName string
	TokenName        string
	StartedAt        time.Time
	EndedAt          time.Time
	EnergyKWh        *big.Rat
	EnergyText       string // the API's decimal, stored as is
	// Invalid is set for voided sessions and sessions replaced by another
	// one; they must not be billed.
	Invalid bool
}

type apiUser struct {
	ID       string `json:"id"`
	Email    string `json:"email"`
	FullName string `json:"fullName"`
}

type apiSession struct {
	ID                  string      `json:"id"`
	AuthorizedUser      *apiUser    `json:"authorizedUser"`
	ChargerID           string      `json:"chargerId"`
	InstallationID      string      `json:"installationId"`
	InstallationName    string      `json:"installationName"`
	DeviceID            string      `json:"deviceId"`
	TokenName           string      `json:"tokenName"`
	StartDateTime       string      `json:"startDateTime"`
	EndDateTime         string      `json:"endDateTime"`
	RecognizedDateTime  string      `json:"recognizedDateTime"`
	Energy              json.Number `json:"energy"`
	Voided              bool        `json:"voided"`
	ReplacedBySessionID string      `json:"replacedBySessionId"`
}

type archivePage struct {
	Sessions []apiSession `json:"sessions"`
	Cursor   string       `json:"cursor"`
	HasMore  bool         `json:"hasMore"`
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{
		Timeout: 60 * time.Second,
		// Never follow redirects: they could replay the login form or the
		// token to another origin.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *Client) base() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return DefaultBaseURL
}

func (c *Client) login(ctx context.Context) error {
	if c.token != "" && time.Now().Before(c.expires) {
		return nil
	}
	form := url.Values{"grant_type": {"password"}, "username": {c.Username}, "password": {c.Password}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base()+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := c.doQuiet(req, &tok); err != nil {
		return fmt.Errorf("zaptec login: %w", err)
	}
	if tok.AccessToken == "" {
		return errors.New("zaptec login: no access token in response")
	}
	c.token = tok.AccessToken
	lifetime := time.Duration(tok.ExpiresIn) * time.Second
	if lifetime <= 0 {
		lifetime = 10 * time.Minute
	}
	c.expires = time.Now().Add(lifetime - lifetime/10)
	return nil
}

// doQuiet is do without the response body in errors (login responses may
// echo request data).
func (c *Client) doQuiet(req *http.Request, out any) error {
	return c.send(req, out, false)
}

func (c *Client) do(req *http.Request, out any) error {
	return c.send(req, out, true)
}

func (c *Client) send(req *http.Request, out any, showBody bool) error {
	req.Header.Set("Accept", "application/json")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	resp, err := c.doWithRetry(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		if !showBody {
			return fmt.Errorf("%s %s: HTTP %d", req.Method, req.URL.Path, resp.StatusCode)
		}
		// Only show the start of the body (problem details).
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "…"
		}
		return fmt.Errorf("%s %s: HTTP %d: %s", req.Method, req.URL.Path, resp.StatusCode, snippet)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	return dec.Decode(out)
}

// ArchivedSessions returns the completed sessions of an installation whose
// end time lies in [from, to), following the result cursor.
func (c *Client) ArchivedSessions(ctx context.Context, installationID string, from, to time.Time) ([]Session, error) {
	if err := c.login(ctx); err != nil {
		return nil, err
	}
	var out []Session
	cursor := ""
	for {
		q := url.Values{
			"InstallationId": {installationID},
			"From":           {from.UTC().Format(time.RFC3339)},
			"To":             {to.UTC().Format(time.RFC3339)},
			"PageSize":       {strconv.Itoa(pageSize)},
		}
		if cursor != "" {
			q.Set("Cursor", cursor)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base()+"/api/sessions/archived?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		var p archivePage
		if err := c.do(req, &p); err != nil {
			return nil, fmt.Errorf("zaptec sessions: %w", err)
		}
		for _, s := range p.Sessions {
			sess, err := convert(s)
			if err != nil {
				return nil, fmt.Errorf("zaptec session %s: %w", s.ID, err)
			}
			if sess.InstallationID == "" {
				sess.InstallationID = installationID
			}
			out = append(out, sess)
		}
		if !p.HasMore {
			return out, nil
		}
		if p.Cursor == "" || p.Cursor == cursor {
			return nil, errors.New("zaptec sessions: more pages announced but no new cursor")
		}
		cursor = p.Cursor
	}
}

// doWithRetry repeats a request answered with 429 Too Many Requests up to
// three times, waiting as long as Retry-After says (at most a minute).
func (c *Client) doWithRetry(req *http.Request) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		if attempt > 0 && req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			req.Body = body
		}
		resp, err := c.httpClient().Do(req)
		if err != nil || resp.StatusCode != http.StatusTooManyRequests || attempt == 3 {
			return resp, err
		}
		wait := 10 * time.Second
		if secs, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && secs >= 0 {
			wait = time.Duration(min(secs, 60)) * time.Second
		}
		_ = resp.Body.Close()
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(wait):
		}
	}
}

func convert(s apiSession) (Session, error) {
	if s.ID == "" {
		return Session{}, errors.New("missing id")
	}
	if s.Voided || s.ReplacedBySessionID != "" {
		// Only the ID matters: the session is removed from the database.
		return Session{ID: s.ID, Invalid: true}, nil
	}
	out := Session{ID: s.ID, ChargerID: s.ChargerID, DeviceID: s.DeviceID, TokenName: s.TokenName,
		InstallationID: s.InstallationID, InstallationName: strings.TrimSpace(s.InstallationName)}
	if u := s.AuthorizedUser; u != nil {
		out.UserID = u.ID
		out.UserEmail = strings.TrimSpace(u.Email)
		out.UserName = strings.TrimSpace(u.FullName)
	}
	var err error
	if out.StartedAt, err = parseTime(s.StartDateTime); err != nil {
		return Session{}, fmt.Errorf("startDateTime: %w", err)
	}
	end := s.EndDateTime
	if end == "" {
		end = s.RecognizedDateTime // end not recorded: when the archive closed it
	}
	if out.EndedAt, err = parseTime(end); err != nil {
		return Session{}, fmt.Errorf("endDateTime: %w", err)
	}
	if out.EndedAt.IsZero() {
		return Session{}, errors.New("no end time")
	}
	energy := s.Energy.String()
	if energy == "" {
		energy = "0"
	}
	e, ok := new(big.Rat).SetString(energy)
	if !ok || e.Sign() < 0 {
		return Session{}, fmt.Errorf("invalid energy %q", energy)
	}
	out.EnergyKWh, out.EnergyText = e, energy
	return out, nil
}

// parseTime reads the API's timestamps. They are UTC; some come without a
// zone designator.
func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unknown time format %q", s)
}
