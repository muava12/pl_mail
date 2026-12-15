package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ── The provider's three requests ─────────────────────────────────────────────

// tokenResponse is what an OAuth token endpoint answers, in the fields this screen
// uses. Error is present instead when the exchange is refused.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
	ErrorDetail  string `json:"error_description"`
}

// exchange trades the code for a token. The client secret goes in the body, which
// is what Google's token endpoint expects for a server-side client.
func (i *Integrations) exchange(ctx context.Context, spec providerSpec, clientID, clientSecret, code, redirectURI string) (tokenResponse, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"redirect_uri":  {redirectURI},
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, i.endpoints(spec).Token,
		strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, errors.New("The provider's token address is not usable.")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var out tokenResponse
	status, err := i.do(req, &out)
	if err != nil {
		return tokenResponse{}, err
	}
	// The provider's own sentence first: a refused grant says why in the body, and
	// "the provider answered 400" is a sentence nobody can act on.
	if out.Error != "" {
		return tokenResponse{}, fmt.Errorf("The provider refused the connection: %s", providerSentence(out))
	}
	if status >= 400 {
		return tokenResponse{}, fmt.Errorf("The provider answered %d to the token request.", status)
	}
	if out.AccessToken == "" {
		return tokenResponse{}, errors.New("The provider answered no access token.")
	}
	return out, nil
}

// linkedAccount asks the provider who authorised the token, which is the account
// the screen reports. Nothing is stored until this answered: a token with no name
// attached is a connection nobody can identify.
func (i *Integrations) linkedAccount(ctx context.Context, spec providerSpec, accessToken string) (string, error) {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, i.endpoints(spec).UserInfo, nil)
	if err != nil {
		return "", errors.New("The provider's profile address is not usable.")
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	var out struct {
		Email string `json:"email"`
	}
	status, err := i.do(req, &out)
	if err != nil {
		return "", err
	}
	if status >= 400 {
		return "", fmt.Errorf("The provider answered %d when asked which account it linked.", status)
	}
	if out.Email == "" {
		return "", errors.New("The provider did not say which account it linked.")
	}
	if len(out.Email) > 100 {
		return "", errors.New("The provider answered an address this server cannot store.")
	}
	return out.Email, nil
}

// do runs one request against the provider, decodes its JSON body and answers the
// status. A transport failure is a sentence of its own, because an unreachable
// provider and a refused request are different things and the screen must not blur
// them.
func (i *Integrations) do(req *http.Request, dst any) (int, error) {
	client := i.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, errors.New("The server could not reach " + req.URL.Host + ". Check this server's network and try again.")
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return resp.StatusCode, errors.New("The provider's answer could not be read.")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return resp.StatusCode, fmt.Errorf("The provider answered %d with something this server does not read.", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// endpoints is the provider's three addresses, or the test's replacement for them.
func (i *Integrations) endpoints(spec providerSpec) Endpoints {
	if spec.Key == googleProvider.Key && i.Google != nil {
		return *i.Google
	}
	return spec.Endpoints
}

// base is the origin a request reached this server at. cmd/plmail supplies the
// same helper the JMAP session document uses; a handler built without it (a test,
// or a future caller) still answers, with the path alone.
func (i *Integrations) base(r *http.Request) string {
	if i.BaseURL == nil {
		return ""
	}
	return i.BaseURL(r)
}

// refusalSentence is what the screen says when the provider refused before it
// returned a code. Google answers a declined consent screen with
// error=access_denied and no description, and the bare code is a log word, not a
// sentence the person who pressed Cancel can act on. A code this file does not
// know goes through as it arrived: the provider's own word beats a sentence
// invented for an error nobody classified.
func refusalSentence(spec providerSpec, refused string) string {
	if refused == "access_denied" {
		return spec.Label + " did not grant access. Nothing was connected. Press Connect to try again."
	}
	return refused
}

// providerSentence is what a token endpoint said, without the code that means
// nothing to the person reading it.
func providerSentence(t tokenResponse) string {
	if t.ErrorDetail != "" {
		return t.ErrorDetail
	}
	if t.Error != "" {
		return t.Error
	}
	return "no reason given"
}
