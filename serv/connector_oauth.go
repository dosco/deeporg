package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// Ax's OnAuthCode expects an immediate reply. The console leaves the site
// during authorization and may land on another replica. Keep the verifier
// in a short-lived sealed continuation, separate from the public state.
type connectorFlow struct {
	Config                            oauth2.Config
	State, Verifier, Issuer, Revision string
	RequireIssuer                     bool
	Expires                           time.Time
}
type connectorSignIn struct {
	Authorize    string `json:"authorize"`
	State        string `json:"state"`
	Continuation string `json:"continuation"`
}

func connectorMetadata(ctx context.Context, c *http.Client, endpoint string) (*oauthex.AuthServerMeta, error) {
	if !connectorURL(endpoint) {
		return nil, errConnector
	}
	u, _ := url.Parse(endpoint)
	root := "https://" + u.Host
	var candidates []string
	req, _ := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	req.Header.Set("Accept", "text/event-stream")
	if res, err := c.Do(req); err == nil {
		res.Body.Close()
		challenges, _ := oauthex.ParseWWWAuthenticate(res.Header.Values("WWW-Authenticate"))
		for _, challenge := range challenges {
			if loc := challenge.Params["resource_metadata"]; strings.EqualFold(challenge.Scheme, "bearer") && connectorURL(loc) {
				candidates = append(candidates, loc)
				break
			}
		}
	}
	base := root + oauthProtectedResourceWellKnown
	candidates = append(candidates, base+u.EscapedPath(), base)
	for _, loc := range slices.Compact(candidates) {
		meta, err := oauthex.GetProtectedResourceMetadata(ctx, loc, endpoint, c)
		if err != nil || len(meta.AuthorizationServers) == 0 {
			continue
		}
		issuer := meta.AuthorizationServers[0]
		if !connectorURL(issuer) {
			return nil, errConnector
		}
		as, err := mcpauth.GetAuthServerMetadata(ctx, issuer, c)
		if err != nil || as == nil || as.Issuer != issuer || !connectorURL(as.AuthorizationEndpoint) || !connectorURL(as.TokenEndpoint) || !slices.Contains(as.CodeChallengeMethodsSupported, "S256") {
			return nil, errConnector
		}
		return as, nil
	}
	return nil, errConnector
}

func (st extensionStore) signIn(ctx context.Context, c *http.Client, v extensionView, origin string) (connectorSignIn, error) {
	var result connectorSignIn
	base, err := url.Parse(origin)
	if err != nil || base.Host == "" || base.Path != "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Scheme != "https" && !(base.Scheme == "http" && isLoopbackHost(base.Hostname()))) {
		return result, errConnector
	}
	redirect := origin + "/user/bots"
	if st.setup {
		redirect = origin + "/admin/setup"
	}
	as, err := connectorMetadata(ctx, c, v.URL)
	if err != nil {
		return result, err
	}
	id := v.ClientID
	if id == "" {
		if !connectorURL(as.RegistrationEndpoint) {
			return result, errConnector
		}
		reg, err := oauthex.RegisterClient(ctx, as.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{
			RedirectURIs: []string{redirect}, TokenEndpointAuthMethod: "none", ClientName: "DeepORG", GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"},
		}, c)
		if err != nil || reg.ClientID == "" || reg.ClientSecret != "" {
			return result, errConnector
		}
		id = reg.ClientID
	}
	flow := connectorFlow{
		State: oauth2.GenerateVerifier(), Verifier: oauth2.GenerateVerifier(), Issuer: as.Issuer, RequireIssuer: as.AuthorizationResponseIssParameterSupported,
		Revision: v.Revision, Expires: time.Now().Add(10 * time.Minute),
		Config: oauth2.Config{ClientID: id, RedirectURL: redirect, Scopes: strings.Fields(v.Scopes), Endpoint: oauth2.Endpoint{
			AuthURL: as.AuthorizationEndpoint, TokenURL: as.TokenEndpoint, AuthStyle: oauth2.AuthStyleInParams,
		}},
	}
	result.State = flow.State
	result.Authorize = flow.Config.AuthCodeURL(flow.State, oauth2.SetAuthURLParam("resource", v.URL), oauth2.SetAuthURLParam("code_challenge_method", "S256"), oauth2.SetAuthURLParam("code_challenge", ax.AxMCPPKCEChallenge(flow.Verifier)))
	raw, err := json.Marshal(flow)
	if err != nil {
		return result, err
	}
	result.Continuation, err = sealStoredConfig(st.keyFor(v.ID, "oauth/"+v.Version+"/"+v.policyVersion), string(raw))
	return result, err
}

func (st extensionStore) exchange(ctx context.Context, c *http.Client, v extensionView, in extensionCommand) (connectorGrant, error) {
	var flow connectorFlow
	raw, err := openStoredConfig(st.keyFor(v.ID, "oauth/"+v.Version+"/"+v.policyVersion), in.Continuation)
	if err != nil || json.Unmarshal([]byte(raw), &flow) != nil || !time.Now().Before(flow.Expires) || flow.Revision != v.Revision || in.State != flow.State || in.Code == "" ||
		(flow.RequireIssuer || in.Issuer != "") && in.Issuer != flow.Issuer {
		return connectorGrant{}, errConnector
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, c)
	token, err := flow.Config.Exchange(ctx, in.Code, oauth2.VerifierOption(flow.Verifier), oauth2.SetAuthURLParam("resource", v.URL))
	if err != nil || !token.Valid() || token.Type() != "Bearer" {
		return connectorGrant{}, errConnector
	}
	return connectorGrant{Token: token, OAuth: &flow.Config}, nil
}

func (st extensionStore) refresh(ctx context.Context, c *http.Client, v *extensionView, g *connectorGrant) error {
	if g.OAuth == nil || g.Token.Valid() {
		return nil
	}
	if !st.connectionCurrent(ctx, *v, false) {
		return errConnector
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, c)
	token, err := g.OAuth.TokenSource(ctx, g.Token).Token()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if connectorTimedOut(err) {
		return context.DeadlineExceeded
	}
	// A temporary failure at the token endpoint needs no new consent.
	var provider *oauth2.RetrieveError
	var transport *url.Error
	switch {
	case errors.As(err, &transport):
		return errConnector
	case errors.As(err, &provider) && provider.Response != nil:
		status := provider.Response.StatusCode
		if status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout {
			return context.DeadlineExceeded
		}
		if status == http.StatusTooManyRequests || status >= 500 || provider.ErrorCode == "temporarily_unavailable" || provider.ErrorCode == "server_error" {
			return errConnector
		}
	}
	if err != nil || !token.Valid() || token.Type() != "Bearer" {
		return errSignInRequired
	}
	g.Token = token
	return st.save(ctx, v, *g)
}
