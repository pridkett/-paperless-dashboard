package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const baseConfig = `
[paperless]
url = "https://file.example.com"
token = "file-token"
`

func TestPrecedenceFlagBeatsEnvAndFile(t *testing.T) {
	t.Setenv(EnvURL, "https://env.example.com")
	path := writeConfig(t, baseConfig)

	cfg, err := Load(Flags{ConfigPath: path, URL: "https://flag.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.URL.Value != "https://flag.example.com" || cfg.URL.Source != SourceFlag {
		t.Errorf("URL = %q from %s, want flag value", cfg.URL.Value, cfg.URL.Source)
	}

	found := false
	for _, w := range cfg.Warnings {
		if strings.Contains(w, "paperless URL") && strings.Contains(w, string(SourceFlag)) {
			found = true
		}
	}
	if !found {
		t.Errorf("expected an override warning for the URL, got %v", cfg.Warnings)
	}
}

func TestPrecedenceEnvBeatsFile(t *testing.T) {
	t.Setenv(EnvToken, "env-token")
	path := writeConfig(t, baseConfig)

	cfg, err := Load(Flags{ConfigPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Token.Value != "env-token" || cfg.Token.Source != SourceEnv {
		t.Errorf("token = %q from %s, want env value", cfg.Token.Value, cfg.Token.Source)
	}
	if len(cfg.Warnings) == 0 {
		t.Error("expected an override warning when env shadows file")
	}
}

func TestDefaultsProduceNoWarnings(t *testing.T) {
	path := writeConfig(t, baseConfig)

	cfg, err := Load(Flags{ConfigPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen.Value != DefaultListen || cfg.Listen.Source != SourceDefault {
		t.Errorf("listen = %q from %s, want default", cfg.Listen.Value, cfg.Listen.Source)
	}
	if len(cfg.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", cfg.Warnings)
	}
}

func TestCheckValidation(t *testing.T) {
	path := writeConfig(t, baseConfig+`
[[check]]
name = "Bad Frequency"
frequency = "fortnightly"
`)
	if _, err := Load(Flags{ConfigPath: path}); err == nil {
		t.Error("expected an error for unknown frequency")
	}
}

func TestCheckDefaults(t *testing.T) {
	path := writeConfig(t, baseConfig+`
[[check]]
name = "Simple"
`)
	cfg, err := Load(Flags{ConfigPath: path})
	if err != nil {
		t.Fatal(err)
	}
	ck := cfg.Checks[0]
	if ck.Frequency != "monthly" || ck.Lookback != 12 {
		t.Errorf("defaults = %s/%d, want monthly/12", ck.Frequency, ck.Lookback)
	}
}

func TestMissingURLFails(t *testing.T) {
	path := writeConfig(t, `[paperless]
token = "t"`)
	if _, err := Load(Flags{ConfigPath: path}); err == nil {
		t.Error("expected an error when no URL is configured")
	}
}

func TestWeeklyDefaults(t *testing.T) {
	path := writeConfig(t, baseConfig+`
[[check]]
name = "Trash"
frequency = "weekly"

[[check]]
name = "Paycheck"
frequency = "biweekly"
week_start = "FRI"
anchor_date = "2026-01-09"
`)
	cfg, err := Load(Flags{ConfigPath: path})
	if err != nil {
		t.Fatal(err)
	}

	if got := cfg.Checks[0].Lookback; got != 12 {
		t.Errorf("weekly lookback = %d, want 12", got)
	}
	if got := cfg.Checks[0].WeekStartDay(); got != time.Monday {
		t.Errorf("unset week_start = %s, want Monday", got)
	}
	if got := cfg.Checks[1].Lookback; got != 8 {
		t.Errorf("biweekly lookback = %d, want 8", got)
	}
	if got := cfg.Checks[1].WeekStartDay(); got != time.Friday {
		t.Errorf("week_start %q = %s, want Friday", cfg.Checks[1].WeekStart, got)
	}
	anchor, ok := cfg.Checks[1].Anchor()
	if !ok || !anchor.Equal(time.Date(2026, time.January, 9, 0, 0, 0, 0, time.Local)) {
		t.Errorf("anchor = %v (ok=%v), want Jan 9 2026", anchor, ok)
	}
}

func TestNoAnchorIsNotAnError(t *testing.T) {
	path := writeConfig(t, baseConfig+`
[[check]]
name = "Paycheck"
frequency = "biweekly"
`)
	cfg, err := Load(Flags{ConfigPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Checks[0].Anchor(); ok {
		t.Error("an unset anchor_date should report no anchor")
	}
}

func TestInvalidWeeklySettings(t *testing.T) {
	cases := map[string]string{
		"week_start":  `week_start = "caturday"`,
		"anchor_date": `anchor_date = "June 8"`,
	}
	for field, line := range cases {
		path := writeConfig(t, baseConfig+`
[[check]]
name = "Paycheck"
frequency = "biweekly"
`+line+"\n")
		_, err := Load(Flags{ConfigPath: path})
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("bad %s: err = %v, want a complaint about %s", field, err, field)
		}
	}
}
