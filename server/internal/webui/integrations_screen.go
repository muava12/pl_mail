package webui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/enc"
)

// integrationLink is the account one person has connected to a provider, as the
// screen reports it: the provider's own name for the account, and when it was
// linked. No token is a field, for the reason no password is one on the accounts
// screen.
type integrationLink struct {
	Account     string `json:"account"`
	ConnectedAt string `json:"connectedAt"`
}

// integrationView is one provider as the screen draws it. Missing names the
// fields still to fill in, so the screen can say what is wrong in its own words
// instead of a sentence the server wrote.
type integrationView struct {
	Provider        string           `json:"provider"`
	Label           string           `json:"label"`
	ConsoleURL      string           `json:"consoleUrl"`
	ClientID        string           `json:"clientId"`
	HasClientSecret bool             `json:"hasClientSecret"`
	Configured      bool             `json:"configured"`
	Missing         []string         `json:"missing"`
	RedirectURI     string           `json:"redirectUri"`
	Linked          *integrationLink `json:"linked"`
}

// integrationsBody is the whole screen in one answer. Both the read and the save
// reply with it, so the screen never merges two shapes.
type integrationsBody struct {
	Providers []integrationView `json:"providers"`
}

// providerConfig is the credential row, as this file needs it. The secret is the
// sealed value: nothing here opens it.
type providerConfig struct {
	ClientID string
	// Secret is set when a secret is stored, and never carries its plaintext.
	Secret string
	// Enabled is the row's is_enabled column. A row this screen writes is always
	// enabled; the column is read anyway, so a row an administrator disabled in
	// the reference is not offered here.
	Enabled bool
}

// connectable reports whether the flow has everything it needs. All three are
// required: a client ID with no secret authorises nothing, and a disabled row is a
// decision not to offer the provider.
func (c providerConfig) connectable() bool {
	return c.Enabled && strings.TrimSpace(c.ClientID) != "" && c.Secret != ""
}

// missing names the fields still to fill in, in the order the screen draws them.
func (c providerConfig) missing() []string {
	out := make([]string, 0, 2)
	if strings.TrimSpace(c.ClientID) == "" {
		out = append(out, "clientId")
	}
	if c.Secret == "" {
		out = append(out, "clientSecret")
	}
	return out
}

// ── Reading and writing the row ───────────────────────────────────────────────

// readConfig reads one provider's row. A missing row is not an error: an
// installation where nobody filled the form in is the state this screen exists to
// explain.
func (i *Integrations) readConfig(ctx context.Context, spec providerSpec) (providerConfig, error) {
	var (
		cfg    providerConfig
		id     *string
		secret *string
	)
	err := i.Store.DB().QueryRow(ctx, `
		SELECT client_id, client_secret, is_enabled FROM integration_provider_config
		WHERE provider = $1`, spec.Key).Scan(&id, &secret, &cfg.Enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return providerConfig{}, nil
	}
	if err != nil {
		return providerConfig{}, fmt.Errorf("read the config of %s: %w", spec.Key, err)
	}
	if id != nil {
		cfg.ClientID = *id
	}
	if secret != nil {
		cfg.Secret = *secret
	}
	return cfg, nil
}

// storeToken writes the connection the callback made. One row per person and
// provider: connecting a second Google account replaces the first, because the
// screen shows one connection and a row nobody can see is a token nobody rotates.
//
// The access and refresh tokens are sealed, like every other credential this
// port stores.
func (i *Integrations) storeToken(ctx context.Context, userID int32, spec providerSpec, account string, token tokenResponse) error {
	key, err := enc.KeyFromEnv()
	if err != nil {
		return fmt.Errorf("token needs a key: %w", err)
	}
	access, err := enc.Seal(token.AccessToken, key)
	if err != nil {
		return fmt.Errorf("seal the access token: %w", err)
	}
	var refresh *string
	if token.RefreshToken != "" {
		box, err := enc.Seal(token.RefreshToken, key)
		if err != nil {
			return fmt.Errorf("seal the refresh token: %w", err)
		}
		refresh = &box
	}
	var expiry *time.Time
	if token.ExpiresIn > 0 {
		at := time.Now().Add(time.Duration(token.ExpiresIn) * time.Second)
		expiry = &at
	}

	_, err = i.Store.DB().Exec(ctx, `
		INSERT INTO integration
			(provider, name, username, oauth_access_token, oauth_refresh_token, oauth_token_expiry,
			 oauth_granted_scopes, is_active, settings, last_checked_at, created_at, updated_at, usr_id)
		VALUES ($1, $2, $2, $3, $4, $5, $6, true, '{}'::jsonb, now(), now(), now(), $7)
		ON CONFLICT (usr_id, provider, name) DO UPDATE SET
			username = EXCLUDED.username,
			oauth_access_token = EXCLUDED.oauth_access_token,
			oauth_refresh_token = COALESCE(EXCLUDED.oauth_refresh_token, integration.oauth_refresh_token),
			oauth_token_expiry = EXCLUDED.oauth_token_expiry,
			oauth_granted_scopes = EXCLUDED.oauth_granted_scopes,
			is_active = true,
			last_checked_at = now(),
			updated_at = now()`,
		spec.Key, account, access, refresh, expiry, token.Scope, userID)
	if err != nil {
		return fmt.Errorf("store the connection to %s: %w", spec.Key, err)
	}
	return nil
}

// linked is the connection this person already has with a provider, if any.
func (i *Integrations) linked(ctx context.Context, userID int32, spec providerSpec) (*integrationLink, error) {
	var (
		account string
		updated time.Time
	)
	err := i.Store.DB().QueryRow(ctx, `
		SELECT username, updated_at FROM integration
		WHERE usr_id = $1 AND provider = $2 AND is_active
		ORDER BY updated_at DESC LIMIT 1`, userID, spec.Key).Scan(&account, &updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the connection of user %d: %w", userID, err)
	}
	return &integrationLink{Account: account, ConnectedAt: updated.UTC().Format(time.RFC3339)}, nil
}

// screen builds the whole body: one view per provider, from the rows and the
// request's own origin.
func (i *Integrations) screen(ctx context.Context, userID int32, r *http.Request) (integrationsBody, error) {
	base := i.base(r)
	out := integrationsBody{Providers: make([]integrationView, 0, len(integrationProviders))}
	for _, spec := range integrationProviders {
		cfg, err := i.readConfig(ctx, spec)
		if err != nil {
			return integrationsBody{}, err
		}
		link, err := i.linked(ctx, userID, spec)
		if err != nil {
			return integrationsBody{}, err
		}
		out.Providers = append(out.Providers, integrationView{
			Provider:        spec.Key,
			Label:           spec.Label,
			ConsoleURL:      spec.Console,
			ClientID:        cfg.ClientID,
			HasClientSecret: cfg.Secret != "",
			Configured:      cfg.connectable(),
			Missing:         cfg.missing(),
			RedirectURI:     RedirectURI(base, spec.Key),
			Linked:          link,
		})
	}
	return out, nil
}
