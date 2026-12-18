package ctl

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/keleyaa/subweb/internal/store"
)

const imageR32 = "example.com/subweb@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestR32GatewayBelongsToSelectedProject(t *testing.T) {
	for _, owner := range []string{"local", "legacy", "ambiguous", "unverified"} {
		t.Run(owner, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services: {}\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("COMPOSE_PROJECT_NAME=subweb-new\n"), 0600); err != nil {
				t.Fatal(err)
			}
			opts := InitOptions{WorkDir: dir, AppDomain: "app.example", APIDomain: "api.example", GatewayImage: imageR32, Stderr: io.Discard}
			opts.Runner = migrationTestRunner(func(_ context.Context, spec CommandSpec) error {
				switch spec.Args[0] {
				case "ps":
					if !slices.Contains(spec.Args, "label=com.docker.compose.project=subweb-new") {
						t.Fatalf("wrong project %v", spec.Args)
					}
					if owner == "unverified" {
						return errors.New("inspect failed")
					}
					other := filepath.Join(dir, "legacy")
					if owner != "legacy" {
						io.WriteString(spec.Stdout, dir+"\n")
					}
					if owner != "local" {
						io.WriteString(spec.Stdout, other+"\n")
					}
				case "network":
					if spec.Args[len(spec.Args)-1] != "subweb-new_default" {
						t.Fatalf("wrong network %v", spec.Args)
					}
					io.WriteString(spec.Stdout, `bridge subweb-new default [{"Gateway":"172.30.0.1","Subnet":"172.30.0.0/16"}]`)
				default:
					t.Fatalf("unexpected %v", spec.Args)
				}
				return nil
			})
			_, err := RunInit(t.Context(), opts)
			env, readErr := ParseEnvFile(filepath.Join(dir, ".env"))
			if readErr != nil || env["COMPOSE_PROJECT_NAME"] != "subweb-new" {
				t.Fatal("lost project name", readErr)
			}
			if owner == "local" {
				if err != nil || env["TRUSTED_PROXY_CIDR"] != "172.30.0.1/32" {
					t.Errorf("local detection: %v", err)
				}
			} else if err == nil || env["TRUSTED_PROXY_CIDR"] != "" || len(env) != 1 {
				t.Errorf("trusted unrelated project or changed source: %v", err)
			}
		})
	}
}

func TestR32ComposeEnvironmentParity(t *testing.T) {
	load := func(file string) []string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", file))
		if err != nil {
			t.Fatal(err)
		}
		var spec struct {
			Services map[string]struct{ Environment []string }
		}
		if err = yaml.Unmarshal(data, &spec); err != nil {
			t.Fatal(err)
		}
		env := spec.Services["subweb"].Environment
		if !slices.Contains(env, "SHORT_LINK_MAX_ACTIVE") {
			t.Errorf("%s missing SHORT_LINK_MAX_ACTIVE", file)
		}
		slices.Sort(env)
		if len(slices.Compact(slices.Clone(env))) != len(env) {
			t.Error("duplicate key in", file)
		}
		return env
	}
	if !slices.Equal(load("compose.yaml"), load("compose.dev.yaml")) {
		t.Error("production and development environment lists differ")
	}
}

func TestR32BackupContainerChoosesOneSnapshotSource(t *testing.T) {
	dir := t.TempDir()
	if _, err := RunInit(t.Context(), InitOptions{WorkDir: dir, AppDomain: "app.example", APIDomain: "api.example", GatewayImage: imageR32}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ImportLegacyLinks([]store.LegacyLinkEntry{{Code: "test", URL: "https://example.org/sub"}}); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		state, source string
		fail          bool
	}{
		{"running", "exec", false}, {"exited", "run", false}, {"created", "run", false}, {"", "run", false},
		{"running", "exec", true}, {"exited", "run", true}, {"paused", "", true}, {"restarting", "", true}, {"running\nexited", "", true}, {"error", "", true},
	} {
		t.Run(tc.state, func(t *testing.T) {
			var calls []string
			dest := filepath.Join(t.TempDir(), "copy.db")
			r := Runtime{WorkDir: dir, Stderr: io.Discard, Runner: migrationTestRunner(func(ctx context.Context, spec CommandSpec) error {
				args := spec.Args[5:]
				calls = append(calls, args[0])
				if args[0] == "ps" {
					if !slices.Equal(args, []string{"ps", "--all", "--format", "{{.State}}\t{{.Label \"com.docker.compose.oneoff\"}}", "subweb"}) {
						t.Errorf("bad service query: %v", args)
					}
					if tc.state == "error" {
						return errors.New("unavailable")
					}
					_, err := io.WriteString(spec.Stdout, tc.state+"\n")
					return err
				}
				want := "exec -T subweb /subweb __dump-db"
				if tc.source == "run" {
					if len(args) < 3 || args[1] != "--name" || !strings.HasPrefix(args[2], "subweb-bkop-") {
						t.Fatalf("backup container must have a unique cleanup name: %v", args)
					}
					args = append([]string{args[0]}, args[3:]...)
					want = "run --rm --no-deps -T --pull never --entrypoint /subweb subweb __dump-db"
				}
				if strings.Join(args, " ") != want {
					t.Errorf("wrong backup command: %v", args)
				}
				if tc.fail {
					io.WriteString(spec.Stdout, "partial")
					return errors.New("stream failed")
				}
				return store.BackupExisting(path, spec.Stdout)
			})}
			err := r.BackupContainer(t.Context(), dest, 0, 0)
			if (err != nil) != tc.fail {
				t.Errorf("failure=%v err=%v", tc.fail, err)
			}
			want := []string{"ps"}
			if tc.source != "" {
				want = append(want, tc.source)
			}
			if !slices.Equal(want, calls) {
				t.Errorf("wrong steps %v", calls)
			}
			if tc.fail {
				for _, name := range []string{dest, dest + ".sha256"} {
					if _, err := os.Lstat(name); !os.IsNotExist(err) {
						t.Error("partial snapshot published")
					}
				}
			} else if err := store.VerifySnapshotFile(dest); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestR32CompatibilityNotes(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", path))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	// Terms must appear together so an unrelated status code cannot satisfy a note.
	assertLine := func(doc string, terms ...string) {
		t.Helper()
		for line := range strings.SplitSeq(doc, "\n") {
			if !slices.ContainsFunc(terms, func(term string) bool { return !strings.Contains(line, term) }) {
				return
			}
		}
		t.Errorf("missing note about %q", terms)
	}
	_, upgrade, found := strings.Cut(read("README.md"), "### 转换与部署兼容性")
	if !found {
		t.Fatal("missing compatibility section")
	}
	upgrade, _, _ = strings.Cut(upgrade, "\n##")
	assertLine(upgrade, "AnyTLS", "idle", "严格", "422")
	assertLine(upgrade, "Hysteria2", "带宽", "间隔", "严格", "422")
	assertLine(upgrade, "拒绝", "rule_incompatible")
	assertLine(upgrade, "INI", "正则", "匹配", "config_invalid")
	cfg := read("docs/configuration.md")
	assertLine(cfg, "工作台", "X 光诊断", "Shadowrocket", "STATUS", "Asia/Shanghai")
	assertLine(cfg, "托管管理", "浏览器本地日期")
	if strings.Contains(cfg, "工作台按浏览器本地日期") {
		t.Error("conflicting time zone instructions")
	}
}

func TestR32StandaloneProxyDefaults(t *testing.T) {
	template, err := os.ReadFile("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, initial, want string
		disabled            bool
	}{
		{"empty", "", "127.0.0.1/32", false},
		{"comments", "# user settings\n\n", "127.0.0.1/32", false},
		{"example", string(template), "127.0.0.1/32", false},
		{"installed", "SUBWEB_IMAGE=" + imageR32 + "\nTRUSTED_PROXY_CIDR=\n", "", false},
		{"custom", "TRUSTED_PROXY_CIDR=192.0.2.1/32\n", "192.0.2.1/32", false},
		{"disabled", string(template), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(tc.initial), 0600); err != nil {
				t.Fatal(err)
			}
			res, err := RunInit(t.Context(), InitOptions{
				WorkDir: dir, AppDomain: "app.example", APIDomain: "api.example",
				GatewayImage: imageR32, TrustedProxyCIDRSet: tc.disabled,
			})
			if err != nil {
				t.Fatal(err)
			}
			env, err := ParseEnvFile(res.EnvFile)
			if err != nil || env["TRUSTED_PROXY_CIDR"] != tc.want {
				t.Errorf("CIDR = %q, want %q, err %v", env["TRUSTED_PROXY_CIDR"], tc.want, err)
			}
		})
	}
}

func TestR32DockerContextExclusions(t *testing.T) {
	data, err := os.ReadFile("../../.dockerignore")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(data))
	for _, pattern := range []string{
		".claude", ".agents", ".gemini", ".codex", ".cursor", ".windsurf", ".worktrees",
		"coverage", "*.db", "*.db.sha256", ".env", ".env.*",
	} {
		if !slices.Contains(lines, "**/"+pattern) {
			t.Errorf("missing recursive exclusion for %q", pattern)
		}
	}
	if slices.Index(lines, "!.env.example") <= slices.Index(lines, "**/.env.*") {
		t.Error("the public root template must survive the environment exclusions")
	}
}
