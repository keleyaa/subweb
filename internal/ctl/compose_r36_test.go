package ctl

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/config"
	"go.yaml.in/yaml/v3"
)

func TestComposeLimitsR36(t *testing.T) {
	for _, file := range []string{"compose.yaml", "compose.dev.yaml"} {
		data, err := os.ReadFile(filepath.Join("..", "..", file))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Services map[string]struct {
				Memory  string `yaml:"mem_limit"`
				CPUs    string
				PIDs    int `yaml:"pids_limit"`
				Logging struct {
					Driver  string
					Options map[string]string
				}
				Environment []string
			}
		}
		if err := yaml.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		s := doc.Services["subweb"]
		if s.Memory != "${SUBWEB_MEM_LIMIT:-1g}" || s.CPUs != "${SUBWEB_CPUS:-1}" || s.PIDs != 256 {
			t.Errorf("%s: missing resource defaults", file)
		}
		if s.Logging.Driver != "json-file" || s.Logging.Options["max-size"] != "10m" || s.Logging.Options["max-file"] != "5" {
			t.Errorf("%s: invalid log rotation", file)
		}
		if !slices.Contains(s.Environment, "CONVERSION_MAX_CONCURRENCY=${CONVERSION_MAX_CONCURRENCY:-4}") || slices.Contains(s.Environment, "CONVERSION_MAX_CONCURRENCY") {
			t.Errorf("%s: wrong Compose concurrency", file)
		}
	}
}

func TestComposeConcurrencyPreflightR36(t *testing.T) {
	dir := t.TempDir()
	result, err := RunInit(t.Context(), InitOptions{WorkDir: dir, AppDomain: "app.example", APIDomain: "api.example", GatewayImage: imageR32})
	if err != nil {
		t.Fatal(err)
	}
	env, err := ParseEnvFile(result.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	env["CONVERSION_MAX_CONCURRENCY_PER_IP"] = "5"
	cfg, err := config.Load(func(k string) string { return env[k] })
	if err != nil || cfg.ConversionMaxConcurrency != 8 {
		t.Fatalf("standalone default changed: %v", err)
	}
	rt := Runtime{WorkDir: dir, EnvFile: result.EnvFile}
	for _, global := range []string{"", "6"} {
		env["CONVERSION_MAX_CONCURRENCY"] = global
		b, err := RenderEnv(env)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(result.EnvFile, b, 0600); err != nil {
			t.Fatal(err)
		}
		_, err = rt.loadEnv()
		if global == "" {
			if err == nil || !strings.Contains(err.Error(), "CONVERSION_MAX_CONCURRENCY_PER_IP") {
				t.Errorf("expected per-IP=5 to exceed the Compose default: %v", err)
			}
		} else if err != nil {
			t.Errorf("Compose global %q with per-IP=5: %v", global, err)
		}
		if _, err := rt.loadContainerEnv(""); err != nil {
			t.Errorf("existing deployment needs access to backup: %v", err)
		}
	}
}
