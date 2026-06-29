package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// defaultWiseBase is the production Wise API base URL. It can be overridden via
// the WISE_API_BASE env var (used by tests and local smoke runs).
const defaultWiseBase = "https://api.transferwise.com"

// ErrWiseUnauthorized is returned when Wise rejects the API token (HTTP 401).
var ErrWiseUnauthorized = errors.New("wise: invalid API token (401)")

// Balance is a single currency balance.
type Balance struct {
	Currency string  `json:"currency"`
	Amount   float64 `json:"amount"`
}

// BalanceResult is the cached, serialisable result returned to clients.
type BalanceResult struct {
	Balances  []Balance `json:"balances"`
	FetchedAt time.Time `json:"fetched_at"`
}

// WiseClient talks to the Wise API and caches the result for a short TTL so
// widget polling and page refreshes do not hammer the upstream API.
type WiseClient struct {
	base       string
	token      string
	profileID  string // optional pinned profile id
	httpClient *http.Client
	ttl        time.Duration

	mu       sync.Mutex
	cache    *BalanceResult
	cachedAt time.Time
}

// NewWiseClient builds a client. base falls back to the production URL when empty.
func NewWiseClient(base, token, profileID string, ttl time.Duration) *WiseClient {
	if base == "" {
		base = defaultWiseBase
	}
	base = strings.TrimRight(base, "/")
	return &WiseClient{
		base:      base,
		token:     token,
		profileID: profileID,
		ttl:       ttl,
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
		},
	}
}

// Balances returns Joe's balances, using the in-memory cache when fresh.
func (c *WiseClient) Balances(ctx context.Context) (*BalanceResult, error) {
	c.mu.Lock()
	if c.cache != nil && time.Since(c.cachedAt) < c.ttl {
		res := c.cache
		c.mu.Unlock()
		return res, nil
	}
	c.mu.Unlock()

	res, err := c.fetch(ctx)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.cache = res
	c.cachedAt = time.Now()
	c.mu.Unlock()
	return res, nil
}

func (c *WiseClient) fetch(ctx context.Context) (*BalanceResult, error) {
	profileID := c.profileID
	if profileID == "" {
		id, err := c.discoverProfileID(ctx)
		if err != nil {
			return nil, err
		}
		profileID = id
	}

	balances, err := c.fetchBalances(ctx, profileID)
	if err != nil {
		return nil, err
	}

	sort.Slice(balances, func(i, j int) bool {
		return balances[i].Currency < balances[j].Currency
	})

	return &BalanceResult{
		Balances:  balances,
		FetchedAt: time.Now().UTC(),
	}, nil
}

// wiseProfile is a trimmed view of GET /v2/profiles items.
type wiseProfile struct {
	ID   int64  `json:"id"`
	Type string `json:"type"` // "personal" | "business"
}

func (c *WiseClient) discoverProfileID(ctx context.Context) (string, error) {
	var profiles []wiseProfile
	if err := c.getJSON(ctx, "/v2/profiles", &profiles); err != nil {
		return "", err
	}
	if len(profiles) == 0 {
		return "", errors.New("wise: no profiles returned")
	}
	// Prefer the personal profile when there is more than one.
	for _, p := range profiles {
		if strings.EqualFold(p.Type, "personal") {
			return fmt.Sprintf("%d", p.ID), nil
		}
	}
	return fmt.Sprintf("%d", profiles[0].ID), nil
}

// wiseBalance is a trimmed view of GET /v4/profiles/{id}/balances items.
type wiseBalance struct {
	Currency string `json:"currency"`
	Amount   struct {
		Value    float64 `json:"value"`
		Currency string  `json:"currency"`
	} `json:"amount"`
}

func (c *WiseClient) fetchBalances(ctx context.Context, profileID string) ([]Balance, error) {
	path := fmt.Sprintf("/v4/profiles/%s/balances?types=STANDARD", profileID)
	var raw []wiseBalance
	if err := c.getJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	out := make([]Balance, 0, len(raw))
	for _, b := range raw {
		cur := b.Currency
		if cur == "" {
			cur = b.Amount.Currency
		}
		out = append(out, Balance{Currency: cur, Amount: b.Amount.Value})
	}
	return out, nil
}

func (c *WiseClient) getJSON(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("wise: network error contacting Wise: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrWiseUnauthorized
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return fmt.Errorf("wise: unexpected status %d from %s", resp.StatusCode, path)
	}

	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		return fmt.Errorf("wise: could not parse Wise response: %w", err)
	}
	return nil
}
