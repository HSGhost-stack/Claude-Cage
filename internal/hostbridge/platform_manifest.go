package hostbridge

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// Platform asks Cage for the plugin platform API: secrets kept in Cage's
// vault on this computer and filled into requests there, and binding
// credentials to proxy nodes. A plugin that declares it is given the
// address and token of the API when its program starts.
type Platform struct {
	Secrets *PlatformSecrets `json:"secrets,omitempty"`
	// Egress lets the plugin list proxy nodes, bind its credentials to one,
	// and run programs whose traffic goes through it.
	Egress bool `json:"egress,omitempty"`
	// OAuth are sign-in recipes Cage runs on this computer for the plugin:
	// the tokens it gets are kept in the vault like secrets, and refreshed
	// there. Needs Secrets, whose hosts bound where the tokens are sent.
	OAuth []OAuthRecipe `json:"oauth,omitempty"`
}

// OAuthRecipe describes an OAuth 2.0 authorization-code sign-in as data.
// Cage opens the authorize page in the user's own browser, receives the
// redirect on a loopback port of this computer, and exchanges the code; no
// code of the plugin takes part.
type OAuthRecipe struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	AuthorizeURL string `json:"authorizeUrl"`
	TokenURL     string `json:"tokenUrl"`
	ClientID     string `json:"clientId"`
	// ClientSecret is for providers whose desktop clients carry a secret
	// that is not secret; most need none.
	ClientSecret string   `json:"clientSecret,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
	// PKCE, S256, is used unless set to false.
	PKCE *bool `json:"pkce,omitempty"`
	// Redirect is where the provider sends the browser back: a loopback
	// host of this computer, a port (0 for any free one) and a path.
	Redirect OAuthRedirect `json:"redirect"`
	// AuthorizeParams are extra query parameters of the authorize page.
	AuthorizeParams map[string]string `json:"authorizeParams,omitempty"`
	// TokenFormat is how the token endpoint takes its request: form (the
	// default, as OAuth 2.0 says) or json.
	TokenFormat string `json:"tokenFormat,omitempty"`
}

// OAuthRedirect is the loopback redirect of a recipe.
type OAuthRedirect struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	Path string `json:"path"`
}

// UsesPKCE reports whether the recipe sends a PKCE challenge.
func (r OAuthRecipe) UsesPKCE() bool { return r.PKCE == nil || *r.PKCE }

// reservedAuthorizeParams are set by Cage itself.
var reservedAuthorizeParams = []string{"response_type", "client_id", "redirect_uri", "state", "code_challenge", "code_challenge_method", "scope"}

func (r OAuthRecipe) check(ids []string) error {
	where := "platform.oauth " + r.ID
	switch {
	case !validID(r.ID) || slices.Contains(ids, r.ID):
		return fmt.Errorf("platform.oauth: id %q is not valid or is repeated", r.ID)
	case r.Title == "" || len(r.Title) > 80:
		return fmt.Errorf("%s: title is missing or too long", where)
	case r.ClientID == "" || len(r.ClientID) > 200 || strings.ContainsAny(r.ClientID, " \t\r\n"):
		return fmt.Errorf("%s: clientId is missing or not valid", where)
	case len(r.ClientSecret) > 200 || strings.ContainsAny(r.ClientSecret, "\r\n"):
		return fmt.Errorf("%s: clientSecret is not valid", where)
	case len(r.Scopes) > 32:
		return fmt.Errorf("%s: at most 32 scopes", where)
	case r.Redirect.Host != "localhost" && r.Redirect.Host != "127.0.0.1":
		return fmt.Errorf("%s: redirect.host must be localhost or 127.0.0.1", where)
	case r.Redirect.Port != 0 && (r.Redirect.Port < 1024 || r.Redirect.Port > 65535):
		return fmt.Errorf("%s: redirect.port must be 0 (any free port) or 1024-65535", where)
	case !strings.HasPrefix(r.Redirect.Path, "/") || len(r.Redirect.Path) > 100 || strings.ContainsAny(r.Redirect.Path, "?# \t"):
		return fmt.Errorf("%s: redirect.path must start with / and hold no query or spaces", where)
	case !r.UsesPKCE():
		// The code passes through the browser and a listener inside the
		// environment, so only PKCE keeps it useless to anything there.
		return fmt.Errorf("%s: pkce cannot be turned off: sign-ins run in the browser inside the workspace, and only PKCE keeps the code useless to anything else there", where)
	case r.TokenFormat != "" && r.TokenFormat != "form" && r.TokenFormat != "json":
		return fmt.Errorf("%s: tokenFormat must be form or json", where)
	case len(r.AuthorizeParams) > 8:
		return fmt.Errorf("%s: at most 8 authorizeParams", where)
	}
	for _, raw := range []string{r.AuthorizeURL, r.TokenURL} {
		if _, _, _, err := pluginplatform.CheckURL(raw); err != nil {
			return fmt.Errorf("%s: %q must be an https address on a public host name", where, raw)
		}
	}
	for _, scope := range r.Scopes {
		if scope == "" || len(scope) > 200 || strings.ContainsAny(scope, " \t\r\n") {
			return fmt.Errorf("%s: scope %q is not valid", where, scope)
		}
	}
	for name, value := range r.AuthorizeParams {
		if name == "" || len(name) > 64 || len(value) > 500 || slices.Contains(reservedAuthorizeParams, name) || strings.ContainsAny(name+value, "\r\n") {
			return fmt.Errorf("%s: authorizeParams %q is not allowed", where, name)
		}
	}
	return nil
}

// CheckOAuthRecipe checks a recipe a plugin sends at run time with the
// rules of a manifest's.
func CheckOAuthRecipe(r OAuthRecipe) error { return r.check(nil) }

// OAuthRecipe returns the plugin's recipe of that id.
func (p *Platform) OAuthRecipe(id string) (OAuthRecipe, bool) {
	if p == nil {
		return OAuthRecipe{}, false
	}
	for _, recipe := range p.OAuth {
		if recipe.ID == id {
			return recipe, true
		}
	}
	return OAuthRecipe{}, false
}

// PlatformSecrets bounds the secrets the plugin may keep in the vault.
type PlatformSecrets struct {
	// Hosts are the host patterns any of the plugin's secrets may ever be
	// sent to; see pluginplatform.ParsePattern.
	Hosts []string `json:"hosts"`
	// Release lets the plugin ask for a secret's value itself, which the
	// user approves for each secret.
	Release bool `json:"release,omitempty"`
}

// platformSince is the first application version that reads platform.
var platformSince = [3]int{0, 2, 5}

// PlatformOf is the plugin's platform declaration, nil without one.
func (m Manifest) PlatformOf() *Platform {
	if m.Contributes == nil {
		return nil
	}
	return m.Contributes.Platform
}

// SecretHosts are the parsed host patterns of the declaration.
func (p *Platform) SecretHosts() []pluginplatform.Pattern {
	if p == nil || p.Secrets == nil {
		return nil
	}
	patterns, _ := pluginplatform.ParsePatterns(p.Secrets.Hosts, pluginplatform.MaxManifestHosts)
	return patterns
}

// PlatformShape is what decides whether two versions ask for the same
// platform access; a change is reviewed like a change of permissions.
func (m Manifest) PlatformShape() []string {
	p := m.PlatformOf()
	if p == nil {
		return nil
	}
	shape := []string{fmt.Sprintf("egress=%t", p.Egress)}
	for _, recipe := range p.OAuth {
		data, _ := json.Marshal(recipe)
		shape = append(shape, "oauth="+string(data))
	}
	if p.Secrets != nil {
		shape = append(shape, fmt.Sprintf("release=%t", p.Secrets.Release))
		for _, host := range p.Secrets.Hosts {
			shape = append(shape, "host="+host)
		}
	}
	return shape
}

func (m Manifest) checkPlatform() error {
	p := m.PlatformOf()
	if p == nil {
		return nil
	}
	if floor, ok := engineFloor(m.Engines.Cage); !ok || slices.Compare(floor[:], platformSince[:]) < 0 {
		return fmt.Errorf("platform needs engines.cage of at least %d.%d.%d", platformSince[0], platformSince[1], platformSince[2])
	}
	if p.Secrets == nil && !p.Egress {
		return fmt.Errorf("platform asks for nothing: declare secrets, egress or both")
	}
	if len(p.OAuth) > 0 && p.Secrets == nil {
		return fmt.Errorf("platform.oauth needs platform.secrets: its hosts bound where the tokens are sent")
	}
	if len(p.OAuth) > 8 {
		return fmt.Errorf("platform.oauth: at most 8 recipes")
	}
	var ids []string
	for _, recipe := range p.OAuth {
		if err := recipe.check(ids); err != nil {
			return err
		}
		ids = append(ids, recipe.ID)
	}
	if len(m.serverCommand()) == 0 {
		return fmt.Errorf("platform needs an MCP server with a command, which is what receives the platform address")
	}
	if p.Secrets != nil {
		if _, ok := pluginplatform.ParsePatterns(p.Secrets.Hosts, pluginplatform.MaxManifestHosts); !ok {
			return fmt.Errorf("platform.secrets.hosts must hold 1 to %d distinct lowercase host patterns such as api.example.com or *.example.com, optionally with :port; IP addresses and local names are not allowed", pluginplatform.MaxManifestHosts)
		}
	}
	return nil
}
