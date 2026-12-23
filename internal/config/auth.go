package config

import (
	"fmt"
	"strings"
)

// Auth configures the optional OpenID Connect sign-in.
type Auth struct {
	PublicURL    Setting // the dashboard's own HTTPS address
	Issuer       Setting
	ClientID     Setting
	ClientSecret Setting
	Group        Setting // members of this group may sign in
}

// Enabled reports whether sign-in is configured. Load rejects a partial
// configuration, so any one setting stands for all of them.
func (a Auth) Enabled() bool { return a.Issuer.Value != "" }

// validateAuth accepts either no sign-in settings or all of them, so that a
// missing one can't quietly leave the dashboard open.
func validateAuth(a Auth) error {
	var missing []string
	settings := []struct {
		name  string
		value string
	}{
		{"public_url", a.PublicURL.Value},
		{"issuer", a.Issuer.Value},
		{"client_id", a.ClientID.Value},
		{"client_secret", a.ClientSecret.Value},
		{"group", a.Group.Value},
	}
	for _, s := range settings {
		if s.value == "" {
			missing = append(missing, s.name)
		}
	}
	if len(missing) == len(settings) {
		return nil
	}
	if len(missing) > 0 {
		return fmt.Errorf("sign-in is only partly configured; [auth] also needs %s", strings.Join(missing, ", "))
	}
	if !strings.HasPrefix(a.PublicURL.Value, "https://") {
		return fmt.Errorf("auth.public_url must start with https://, or browsers will drop the session cookie")
	}
	return nil
}
