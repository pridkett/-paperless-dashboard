package config

import (
	"strings"
	"testing"
)

func TestAuthAllOrNothing(t *testing.T) {
	base := Flags{URL: "https://paperless.example.com", Token: "t"}
	full := base
	full.PublicURL, full.OIDCIssuer = "https://dash.example.com", "https://id.example.com"
	full.OIDCClientID, full.OIDCClientSecret, full.OIDCGroup = "id", "secret", "admins"

	partial := full
	partial.OIDCIssuer = ""
	insecure := full
	insecure.PublicURL = "http://dash.example.com"

	for name, tt := range map[string]struct {
		flags   Flags
		enabled bool
		err     string
	}{
		"none":     {base, false, ""},
		"all":      {full, true, ""},
		"partial":  {partial, false, "also needs issuer"},
		"insecure": {insecure, false, "https://"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir()) // no config.toml here
			for _, env := range []string{EnvURL, EnvToken, EnvListen, EnvPublicURL, EnvIssuer, EnvClientID, EnvClientSecret, EnvGroup} {
				t.Setenv(env, "")
			}
			cfg, err := Load(tt.flags)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Auth.Enabled() != tt.enabled {
				t.Errorf("Enabled() = %v", cfg.Auth.Enabled())
			}
		})
	}
}
