package config

import (
	"strings"
	"testing"
	"time"
)

func TestShortLinkDailyQuotaConfiguration(t *testing.T) {
	env := map[string]string{
		"APP_DOMAIN": "sub.example.com", "API_DOMAIN": "api.example.com", "SHORT_DOMAIN": "s.example.com",
		"IP_HASH_SECRET": strings.Repeat("a", 64), "TURNSTILE_ENABLED": "false",
		"SHORT_LINK_DAILY_LIMIT": "75", "SHORT_LINK_DAILY_WINDOW_SECONDS": "3600",
	}
	cfg, err := Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ShortLinkDailyLimit != 75 || cfg.ShortLinkDailyWindow != time.Hour {
		t.Fatalf("loaded daily quota = %d per %s", cfg.ShortLinkDailyLimit, cfg.ShortLinkDailyWindow)
	}
}

func TestLoadValidProfiles(t *testing.T) {
	hexSecret := strings.Repeat("a", 64)
	adminToken := strings.Repeat("b", 64)

	t.Run("full single-container profile with short links and managed subscriptions", func(t *testing.T) {
		env := map[string]string{
			"APP_DOMAIN":                        "sub.example.com",
			"API_DOMAIN":                        "api.example.com",
			"SHORT_DOMAIN":                      "s.example.com",
			"API_URL":                           "https://api.example.com/",
			"IP_HASH_SECRET":                    hexSecret,
			"TURNSTILE_SITE_KEY":                "site-key",
			"TURNSTILE_SECRET_KEY":              "secret-key",
			"MANAGED_SUBSCRIPTIONS_ENABLED":     "true",
			"MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN": adminToken,
			"TRUSTED_PROXY_CIDR":                "127.0.0.1/32",
			"CONVERSION_MAX_CONCURRENCY":        "12",
			"CONVERSION_RATE_MAX_KEYS":          "4096",
			"CONVERSION_MAX_CONCURRENCY_PER_IP": "4",
		}
		cfg, err := Load(func(k string) string { return env[k] })
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.ConversionRateMaxKeys != 4096 {
			t.Fatalf("ConversionRateMaxKeys = %d, want 4096", cfg.ConversionRateMaxKeys)
		}
		if cfg.APIURL != "https://api.example.com" {
			t.Fatalf("APIURL = %q, want trailing slash stripped", cfg.APIURL)
		}
		if !cfg.NeedsPersistentStore() {
			t.Fatal("expected NeedsPersistentStore() = true")
		}
	})

	t.Run("stateless conversion-only profile needs no secrets or store", func(t *testing.T) {
		env := map[string]string{
			"APP_DOMAIN":          "sub.example.com",
			"API_DOMAIN":          "api.example.com",
			"SHORT_LINKS_ENABLED": "false",
		}
		cfg, err := Load(func(k string) string { return env[k] })
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.NeedsPersistentStore() {
			t.Fatal("expected stateless profile NeedsPersistentStore() = false")
		}
		if cfg.TurnstileEnabled {
			t.Fatal("expected TurnstileEnabled = false when short links disabled")
		}
	})
}

func TestListenAddressAcceptsHostnames(t *testing.T) {
	for _, address := range []string{"subweb:8080", "svc.internal:8080", "localhost.:8080"} {
		env := map[string]string{"APP_DOMAIN": "sub.example.com", "API_DOMAIN": "api.example.com", "SHORT_LINKS_ENABLED": "false", "LISTEN_ADDR": address}
		if _, err := Load(func(k string) string { return env[k] }); err != nil {
			t.Errorf("%s: %v", address, err)
		}
	}
	for _, address := range []string{"bad..name:8080", "bad_name:8080", "-bad:8080", "*.example:8080"} {
		env := map[string]string{"APP_DOMAIN": "sub.example.com", "API_DOMAIN": "api.example.com", "SHORT_LINKS_ENABLED": "false", "LISTEN_ADDR": address}
		if _, err := Load(func(k string) string { return env[k] }); err == nil {
			t.Errorf("accepted invalid host %q", address)
		}
	}
}

func TestLoadRejectsWhitespaceInSecretValues(t *testing.T) {
	for _, key := range []string{"IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN", "TURNSTILE_SECRET_KEY", "TURNSTILE_SITE_KEY"} {
		env := map[string]string{
			"APP_DOMAIN": "sub.example.com", "API_DOMAIN": "api.example.com", "SHORT_DOMAIN": "s.example.com",
			"IP_HASH_SECRET": strings.Repeat("a", 64), "MANAGED_SUBSCRIPTIONS_ENABLED": "true",
			"MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN": strings.Repeat("b", 64),
			"TURNSTILE_ENABLED":                 "true", "TURNSTILE_SITE_KEY": "site-key", "TURNSTILE_SECRET_KEY": "secret-key",
		}
		env[key] += " "
		if _, err := Load(func(name string) string { return env[name] }); err == nil {
			t.Errorf("accepted whitespace in %s", key)
		}
	}
}

func TestLoadRejectsInvalidConfiguration(t *testing.T) {
	hexSecret := strings.Repeat("c", 64)
	cases := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "duplicate app and api domains",
			env: map[string]string{
				"APP_DOMAIN":          "same.example.com",
				"API_DOMAIN":          "same.example.com",
				"SHORT_LINKS_ENABLED": "false",
			},
		},
		{
			name: "insecure public http api url",
			env: map[string]string{
				"APP_DOMAIN":          "sub.example.com",
				"API_DOMAIN":          "api.example.com",
				"API_URL":             "http://api.example.com",
				"SHORT_LINKS_ENABLED": "false",
			},
		},
		{
			name: "short links missing turnstile secret",
			env: map[string]string{
				"APP_DOMAIN":     "sub.example.com",
				"API_DOMAIN":     "api.example.com",
				"SHORT_DOMAIN":   "s.example.com",
				"IP_HASH_SECRET": hexSecret,
			},
		},
		{
			name: "managed links missing 64-hex admin token",
			env: map[string]string{
				"APP_DOMAIN":                        "sub.example.com",
				"API_DOMAIN":                        "api.example.com",
				"SHORT_LINKS_ENABLED":               "false",
				"MANAGED_SUBSCRIPTIONS_ENABLED":     "true",
				"MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN": "short",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Load(func(k string) string { return tc.env[k] }); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestAPIURLRequiresAnOrigin(t *testing.T) {
	for _, raw := range []string{"https://api.example.com:65536", "https://api.example.com:0", "https://api.example.com:", "http://localhost:/", "https://api.example.com?", "https://api.example.com#", "https://api.example.com/prefix"} {
		if _, err := normalizeAPIURL(raw); err == nil {
			t.Errorf("normalizeAPIURL(%q) accepted invalid URL", raw)
		}
	}
	if _, err := normalizeAPIURL("https://user:private-fixture@api.example.com"); err == nil || strings.Contains(err.Error(), "private-fixture") {
		t.Fatalf("invalid API URL was accepted or echoed in the error: %v", err)
	}
}

func TestLowMappedHostPortDoesNotChangeServerListenAddress(t *testing.T) {
	env := map[string]string{
		"APP_DOMAIN": "sub.example.com", "API_DOMAIN": "api.example.com",
		"SHORT_LINKS_ENABLED": "false", "SUBWEB_PORT": "443", "LISTEN_ADDR": "127.0.0.1:8080",
	}
	load := func() (Config, error) { return Load(func(k string) string { return env[k] }) }
	cfg, err := load()
	if err != nil || cfg.HostPort != 443 || cfg.ListenAddr != env["LISTEN_ADDR"] {
		t.Fatalf("valid host port changed process configuration: %+v, %v", cfg, err)
	}
	for _, invalid := range []string{"0", "65536"} {
		env["SUBWEB_PORT"] = invalid
		if _, err := load(); err == nil {
			t.Errorf("accepted invalid host mapping %s", invalid)
		}
	}
}

func TestAllowEmptyDatabaseBooleanValues(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
		valid bool
	}{
		{"1", true, true},
		{"0", false, true},
		{"true", true, true},
		{"false", false, true},
		{"yes", false, false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			env := map[string]string{
				"APP_DOMAIN": "sub.example.com", "API_DOMAIN": "api.example.com",
				"SHORT_LINKS_ENABLED": "false", "SUBWEB_ALLOW_EMPTY_DB": tc.value,
			}
			cfg, err := Load(func(key string) string { return env[key] })
			if (err == nil) != tc.valid {
				t.Fatalf("Load returned %v for %q", err, tc.value)
			}
			if err == nil && cfg.AllowEmptyDatabase != tc.want {
				t.Fatalf("AllowEmptyDatabase = %t, want %t", cfg.AllowEmptyDatabase, tc.want)
			}
		})
	}
}

func TestLoadRejectsZeroSecretPlaceholders(t *testing.T) {
	zero := strings.Repeat("0", 64)
	if !IsHex64(zero) {
		t.Fatal("a placeholder is still syntactically hexadecimal")
	}
	for _, key := range []string{"IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"} {
		t.Run(key, func(t *testing.T) {
			env := map[string]string{"APP_DOMAIN": "app.example.test", "API_DOMAIN": "api.example.test", "SHORT_DOMAIN": "s.example.test", "TURNSTILE_ENABLED": "false", "IP_HASH_SECRET": strings.Repeat("a", 64), "MANAGED_SUBSCRIPTIONS_ENABLED": "true", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN": strings.Repeat("b", 64)}
			env[key] = zero
			_, err := Load(func(k string) string { return env[k] })
			if err == nil || !strings.Contains(err.Error(), key) || strings.Contains(err.Error(), zero) {
				t.Fatalf("missing safe error for %s", key)
			}
		})
	}
}

func TestShortLinkMaxActive(t *testing.T) {
	values := map[string]string{"APP_DOMAIN": "app.example.com", "API_DOMAIN": "api.example.com", "SHORT_DOMAIN": "s.example.com", "IP_HASH_SECRET": strings.Repeat("a", 64), "TURNSTILE_ENABLED": "false"}
	for input, want := range map[string]int{"": 100000, "1": 1, "10000000": 10000000, "0": 0, "10000001": 0, "-1": 0, "bad": 0} {
		values["SHORT_LINK_MAX_ACTIVE"] = input
		cfg, err := Load(func(k string) string { return values[k] })
		if (err == nil) != (want != 0) || err == nil && cfg.ShortLinkMaxActive != want {
			t.Errorf("%q produced %d, %v", input, cfg.ShortLinkMaxActive, err)
		}
	}
}
