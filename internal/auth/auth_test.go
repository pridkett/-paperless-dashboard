package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	"golang.org/x/oauth2"

	"github.com/pridkett/paperless-dashboard/internal/config"
)

const secretPage = "Eversource $174.87"

// idp is a minimal OpenID Connect provider. Tests adjust what it issues.
type idp struct {
	*httptest.Server
	groups    []string
	audience  string
	nonce     string
	challenge string
	expiry    time.Time
	signer    *rsa.PrivateKey
}

func newIDP(t *testing.T) *idp {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &idp{groups: []string{"admins"}, audience: "client", expiry: time.Now().Add(time.Hour), signer: key}
	meta := &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public().(crypto.PublicKey), KeyID: "k", Algorithm: "RS256"}}}
	mux := http.NewServeMux()
	mux.Handle("/", meta)
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("code") != "good" || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != p.challenge {
			http.Error(w, "bad code", http.StatusBadRequest)
			return
		}
		groups, _ := json.Marshal(p.groups)
		claims := fmt.Sprintf(`{"iss":%q,"aud":%q,"sub":"u1","exp":%d,"nonce":%q,"groups":%s}`,
			p.URL, p.audience, p.expiry.Unix(), p.nonce, groups)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"access_token": "a", "token_type": "Bearer",
			"id_token": oidctest.SignIDToken(p.signer, "k", "RS256", claims),
		})
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	meta.SetIssuer(p.URL)
	return p
}

func newGate(t *testing.T, p *idp) (*Gate, http.Handler) {
	t.Helper()
	set := func(v string) config.Setting { return config.Setting{Value: v} }
	g, err := New(t.Context(), config.Auth{
		PublicURL: set("https://dash.example.com/"), Issuer: set(p.URL),
		ClientID: set("client"), ClientSecret: set("secret"), Group: set("admins"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, g.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, secretPage)
	}))
}

func do(h http.Handler, method, target string, cookies ...*http.Cookie) *http.Response {
	r := httptest.NewRequest(method, target, nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec.Result()
}

func cookieNamed(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name && c.MaxAge > 0 {
			return c
		}
	}
	return nil
}

// begin opens the dashboard signed out and returns the flow cookie and state.
func begin(t *testing.T, h http.Handler, p *idp) (*http.Cookie, string) {
	t.Helper()
	resp := do(h, http.MethodGet, "/")
	loc, err := resp.Location()
	if err != nil || resp.StatusCode != http.StatusFound || !strings.HasPrefix(loc.String(), p.URL+"/auth?") {
		t.Fatalf("status %d, location %v; want a redirect to the provider", resp.StatusCode, loc)
	}
	q := loc.Query()
	if got := q.Get("redirect_uri"); got != "https://dash.example.com/auth/callback" {
		t.Fatalf("redirect_uri = %q", got)
	}
	p.nonce, p.challenge = q.Get("nonce"), q.Get("code_challenge")
	return cookieNamed(resp, flowCookie), q.Get("state")
}

func callbackURL(state, code string) string {
	return callbackPath + "?" + url.Values{"state": {state}, "code": {code}}.Encode()
}

func TestSignIn(t *testing.T) {
	p := newIDP(t)
	g, h := newGate(t, p)
	flow, state := begin(t, h, p)

	resp := do(h, http.MethodGet, callbackURL(state, "good"), flow)
	session := cookieNamed(resp, sessionCookie)
	if resp.StatusCode != http.StatusSeeOther || session == nil {
		t.Fatalf("status %d, session %v; want a session", resp.StatusCode, session)
	}
	if !session.HttpOnly || !session.Secure || session.SameSite != http.SameSiteLaxMode {
		t.Errorf("weak session cookie: %v", session)
	}

	resp = do(h, http.MethodGet, "/", session)
	if body, _ := io.ReadAll(resp.Body); string(body) != secretPage {
		t.Errorf("signed-in page = %q", body)
	}

	g.sessions[session.Value] = time.Now().Add(-time.Second)
	if resp := do(h, http.MethodGet, "/", session); resp.StatusCode != http.StatusFound {
		t.Errorf("expired session got status %d, want a new sign-in", resp.StatusCode)
	}
}

func TestSignInDenied(t *testing.T) {
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		tamper   func(*idp)
		state    string
		code     string
		noCookie bool
	}{
		"other group":     {tamper: func(p *idp) { p.groups = []string{"family"} }},
		"no groups":       {tamper: func(p *idp) { p.groups = nil }},
		"wrong audience":  {tamper: func(p *idp) { p.audience = "another-app" }},
		"wrong nonce":     {tamper: func(p *idp) { p.nonce = "replayed" }},
		"expired token":   {tamper: func(p *idp) { p.expiry = time.Now().Add(-time.Hour) }},
		"forged token":    {tamper: func(p *idp) { p.signer = other }},
		"wrong state":     {state: "forged"},
		"bad code":        {code: "bad"},
		"another browser": {noCookie: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p := newIDP(t)
			g, h := newGate(t, p)
			flow, state := begin(t, h, p)
			if tt.tamper != nil {
				tt.tamper(p)
			}
			if tt.state != "" {
				state = tt.state
			}
			code := "good"
			if tt.code != "" {
				code = tt.code
			}
			var cookies []*http.Cookie
			if !tt.noCookie {
				cookies = append(cookies, flow)
			}
			resp := do(h, http.MethodGet, callbackURL(state, code), cookies...)
			if resp.StatusCode != http.StatusForbidden || cookieNamed(resp, sessionCookie) != nil || len(g.sessions) != 0 {
				t.Errorf("status %d with %d sessions, want 403 and none", resp.StatusCode, len(g.sessions))
			}
		})
	}
}

func TestSignedOut(t *testing.T) {
	_, h := newGate(t, newIDP(t))
	forged := &http.Cookie{Name: sessionCookie, Value: "guess"}
	for _, tt := range []struct {
		method, target string
		want           int
	}{
		{http.MethodGet, "/", http.StatusFound},
		{http.MethodGet, "/anything", http.StatusFound},
		{http.MethodHead, "/", http.StatusSeeOther},
		{http.MethodPost, "/refresh", http.StatusSeeOther},
		{http.MethodPost, "/static/style.css", http.StatusSeeOther},
		{http.MethodGet, "/static/style.css", http.StatusOK},
	} {
		resp := do(h, tt.method, tt.target, forged)
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != tt.want || (tt.want != http.StatusOK && strings.Contains(string(body), secretPage)) {
			t.Errorf("%s %s = %d %q, want %d", tt.method, tt.target, resp.StatusCode, body, tt.want)
		}
	}
}
