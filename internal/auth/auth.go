// Package auth puts an OpenID Connect sign-in in front of the dashboard.
// Sessions live in memory: a restart sends browsers back through the identity
// provider, which normally still has them signed in.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/pridkett/paperless-dashboard/internal/config"
)

const (
	callbackPath = "/auth/callback"

	// The __Host- prefix makes browsers insist on HTTPS and this exact host.
	sessionCookie = "__Host-paperless-dashboard"
	flowCookie    = "__Host-paperless-dashboard-login"

	sessionTTL = 12 * time.Hour
	flowTTL    = 5 * time.Minute
)

// Gate admits members of one group and sends everyone else to sign in.
type Gate struct {
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
	client   *http.Client
	group    string

	mu       sync.Mutex
	sessions map[string]time.Time // session token -> expiry
}

// New discovers the identity provider's endpoints.
func New(ctx context.Context, cfg config.Auth) (*Gate, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, client), cfg.Issuer.Value)
	if err != nil {
		return nil, err
	}
	return &Gate{
		oauth: oauth2.Config{
			ClientID:     cfg.ClientID.Value,
			ClientSecret: cfg.ClientSecret.Value,
			RedirectURL:  strings.TrimRight(cfg.PublicURL.Value, "/") + callbackPath,
			Endpoint:     provider.Endpoint(),
			Scopes:       []string{oidc.ScopeOpenID, "groups"},
		},
		verifier: provider.Verifier(&oidc.Config{ClientID: cfg.ClientID.Value}),
		client:   client,
		group:    cfg.Group.Value,
		sessions: make(map[string]time.Time),
	}, nil
}

// Require serves next to signed-in browsers only. Static assets stay public:
// they hold no data, and they let a health check reach the server.
func (g *Gate) Require(next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+callbackPath, g.callback)
	mux.Handle("GET /static/", next)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		switch {
		case g.signedIn(r):
			next.ServeHTTP(w, r)
		case r.Method == http.MethodGet:
			g.login(w, r)
		default:
			http.Redirect(w, r, "/", http.StatusSeeOther)
		}
	})
	return mux
}

func (g *Gate) signedIn(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return time.Now().Before(g.sessions[c.Value])
}

// login starts the authorization code flow. The state and nonce are derived
// from the PKCE verifier in the browser's cookie, so an unfinished sign-in
// needs no storage here.
func (g *Gate) login(w http.ResponseWriter, r *http.Request) {
	verifier := oauth2.GenerateVerifier()
	setCookie(w, flowCookie, verifier, flowTTL)
	http.Redirect(w, r, g.oauth.AuthCodeURL(digest("state", verifier),
		oauth2.S256ChallengeOption(verifier),
		oidc.Nonce(digest("nonce", verifier))), http.StatusFound)
}

func (g *Gate) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	setCookie(w, flowCookie, "", -1)

	if err := g.verify(r); err != nil {
		log.Printf("sign-in denied: %v", err)
		// Not a redirect: the provider would sign the same user in and loop.
		http.Error(w, "Sign-in denied. Open the dashboard to try again, or ask for access.", http.StatusForbidden)
		return
	}

	token, now := rand.Text(), time.Now()
	g.mu.Lock()
	for t, expiry := range g.sessions {
		if now.After(expiry) {
			delete(g.sessions, t)
		}
	}
	g.sessions[token] = now.Add(sessionTTL)
	g.mu.Unlock()

	setCookie(w, sessionCookie, token, sessionTTL)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// verify completes the flow and checks that the user belongs to the group.
func (g *Gate) verify(r *http.Request) error {
	c, err := r.Cookie(flowCookie)
	if err != nil || c.Value == "" {
		return fmt.Errorf("no sign-in in progress")
	}
	verifier, q := c.Value, r.URL.Query()
	if q.Get("state") != digest("state", verifier) {
		return fmt.Errorf("state does not match")
	}
	if e := q.Get("error"); e != "" {
		return fmt.Errorf("provider returned %q", e)
	}

	ctx := oidc.ClientContext(r.Context(), g.client)
	token, err := g.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		return fmt.Errorf("exchanging code: %w", err)
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := g.verifier.Verify(ctx, raw)
	if err != nil {
		return fmt.Errorf("verifying ID token: %w", err)
	}
	if id.Nonce != digest("nonce", verifier) {
		return fmt.Errorf("nonce does not match")
	}
	var claims struct {
		Groups []string `json:"groups"`
	}
	if err := id.Claims(&claims); err != nil {
		return fmt.Errorf("reading claims: %w", err)
	}
	if !slices.Contains(claims.Groups, g.group) {
		return fmt.Errorf("user %s is not in group %q", id.Subject, g.group)
	}
	return nil
}

// setCookie stores a cookie for ttl; a negative ttl deletes it.
func setCookie(w http.ResponseWriter, name, value string, ttl time.Duration) {
	age := int(ttl.Seconds())
	if ttl < 0 {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: age,
		// Lax, because the provider's redirect back is a cross-site navigation.
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func digest(purpose, verifier string) string {
	sum := sha256.Sum256([]byte(purpose + ":" + verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
