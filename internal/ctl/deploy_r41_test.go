package ctl

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestR41DynamicNginxPort(t *testing.T) {
	s := fileR39(t, "scripts/verify-deployment.sh")
	for _, tc := range []struct{ name, from, to string }{
		{"fixed", `(?ms)^listener=\$\(.*?^read -r family https_port <<< "\$listener"$`, "family=ipv4; https_port=443"},
		{"mapping", `-p "127\.0\.0\.1::\$https_port"`, `-p "127.0.0.1::443"`},
		{"lookup", `"\$https_port/tcp"`, `"443/tcp"`},
		{"override", `(?m)^read -r family https_port <<< "\$listener"$`, "read -r family https_port <<< \"$listener\"\nhttps_port=443"},
		{"bounds", `65535`, "65536"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutant := regexp.MustCompile(tc.from).ReplaceAllLiteralString(s, tc.to)
			if mutant == s {
				t.Fatalf("missing port check %s", tc.from)
			}
			path := filepath.Join(t.TempDir(), "verifier.sh")
			if err := os.WriteFile(path, []byte(mutant), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "bash", "../../scripts/verify-deployment-selftest.sh", "--static", path)
			if out, err := cmd.CombinedOutput(); err == nil || !bytes.Contains(out, []byte("missing required check")) {
				t.Errorf("broken listener escaped static gate: %v %s", err, out)
			}
		})
	}
}

func checkListener41(t *testing.T, conf, want string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "bash", "../../scripts/verify-deployment.sh", "--check-listener")
	cmd.Stdin = strings.NewReader(conf)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if want == "" {
		if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || len(out) != 0 {
			t.Errorf("invalid listener: %v stdout=%q stderr=%q", err, out, stderr.String())
		}
	} else if err != nil || string(out) != want+"\n" || stderr.Len() != 0 {
		t.Errorf("want %s got %q (%v), stderr=%q", want, out, err, stderr.String())
	}
}

func TestR41ListenPort(t *testing.T) {
	for _, tc := range []struct{ listen, want string }{
		{"443 ssl", "ipv4 443"}, {"*:8443 ssl default_server", "ipv4 8443"}, {"0.0.0.0:8443 ssl", "ipv4 8443"}, {"[::]:9443 ssl", "ipv6 9443"},
		{"80", ""}, {"0 ssl", ""}, {"65536 ssl", ""}, {"invalid ssl", ""}, {"127.0.0.1:443 ssl", ""},
	} {
		t.Run(tc.listen, func(t *testing.T) { checkListener41(t, "server {\n  listen "+tc.listen+";\n}\n", tc.want) })
	}
}

func TestR41ReleaseMutations(t *testing.T) {
	w := fileR39(t, ".github/workflows/release.yml")
	m := fileR39(t, "docs/deployment.md")
	for _, item := range []string{
		`"$bundle_dir/subweb"`, "compose.yaml ", ".env.example ", `LICENSE "$bundle_dir/"`,
		"architecture,", "configuration,", "deployment,", ",operations",
		`"$bundle_dir/deploy/images.env"`, "deploy/nginx ", "deploy/systemd ",
		`> "$bundle_dir/README.md"`, `tar -C "$bundle_dir" -czf "$archive" .`,
		`tar -tzf "$archive" | grep -Fx './LICENSE'`, `tar -tzf "$archive" | grep -Fx './scripts/verify-deployment.sh'`,
		`tar -xOzf "$archive" ./LICENSE | cmp - LICENSE`, `tar -xzf "$archive" -C "$check_dir" ./scripts`,
		`for script in scripts/{verify-deployment.sh,verify-deployment-selftest.sh,verify-nginx-r50.sh,release-tags.sh}; do`,
		`test -x "$check_dir/$script"`, `cmp "$script" "$check_dir/$script"`,
	} {
		t.Run("workflow/"+item, func(t *testing.T) {
			broken := strings.Replace(w, item, "", 1)
			if w == broken || releaseScripts40(broken, m) {
				t.Errorf("omission not detected: %s", item)
			}
		})
	}
	for _, extra := range []string{`cp extra "$bundle_dir/"`, `cp -R more "$bundle_dir/deploy/"`, `cp docs/new.md "$bundle_dir/docs/"`} {
		if releaseScripts40(w+"\n"+extra, m) {
			t.Errorf("unlisted file passed: %s", extra)
		}
	}
	for _, path := range []string{"subweb", "compose.yaml", ".env.example", "README.md", "LICENSE", "deploy/images.env", "deploy/nginx", "deploy/systemd", "docs/architecture.md", "docs/configuration.md", "docs/deployment.md", "docs/operations.md", "scripts/verify-deployment.sh", "scripts/verify-deployment-selftest.sh", "scripts/verify-nginx-r50.sh", "scripts/release-tags.sh"} {
		t.Run("manual/"+path, func(t *testing.T) {
			broken := strings.Replace(m, "`"+path+"`", "", 1)
			if m == broken || releaseScripts40(w, broken) {
				t.Errorf("manual missing %s", path)
			}
		})
	}
	if releaseScripts40(w, strings.Replace(m, "`LICENSE`", "`LICENSE`、`extra`", 1)) {
		t.Error("extra entry in manual passed")
	}
}

func TestR41ListenerLayout(t *testing.T) {
	for _, tc := range []struct{ name, conf, want string }{
		{"crlf", "server {\r\n  listen 8443 ssl\r\n    default_server;\r\n}\r\n", "ipv4 8443"},
		{"split", "server\n{\n listen 8443 ssl;\n}\n", "ipv4 8443"},
		{"compact", "server{\n listen 8443 ssl;\n}\n", "ipv4 8443"},
		{"single", "server { listen 8443 ssl; }", "ipv4 8443"},
		{"nested", "server {\n location / {\n }\n listen 8443 ssl;\n}\n", "ipv4 8443"},
		{"v6", "server{ listen 80; listen [::]:9443 ssl ipv6only=on; }", "ipv6 9443"},
		{"multi", "server{listen [::]:8443 ssl; listen *:7443 ssl; listen 9443 ssl;}", "ipv4 7443"},
		{"comments", "# server{listen 123 ssl;}\nserver # a\n{ set $v '}; #'; listen 8443\n ssl; }", "ipv4 8443"},
		{"ignore", "upstream u { server 127.0.0.1:9999; }\nserver { set $v \"{ listen 123 ssl; }\"; listen 443 ssl; }", "ipv4 443"},
		{"quoted-server", "log_format quoted \"a\nserver {\n listen 443 ssl;\n}\nb\";", ""},
		{"quoted-listener", "server { set $v 'a\nlisten 1111 ssl;\nb'; listen 8443 ssl; }", "ipv4 8443"},
		{"quoted-end", "server { set $v \"a\n}\nb\"; listen 8443 ssl; }", "ipv4 8443"},
		{"quoted-crlf", "server { set $v \"a\\\"\r\nlisten 1111 ssl;\r\nb\"; listen [::]:8443 ssl; }", "ipv6 8443"},
		{"ignore-inner", "server { location / { listen 8443 ssl; } }", ""},
		{"truncated", "server { listen 8443 ssl;", ""},
		{"extra-close", "server { listen 8443 ssl; } }", ""},
		{"unfinished-quote", "server { listen 8443 ssl; set $v \"abc", ""},
		{"trailing-token", "server { listen 8443 ssl; } incomplete", ""},
		{"no-ssl", "server { listen 8443; # ssl\n}", ""},
		{"bad-second", "server { listen 8443 ssl; listen [::]:0 ssl; }", ""},
		{"bad-port", "server{listen 65536 ssl;}", ""},
		{"missing", "server { }", ""},
	} {
		t.Run(tc.name, func(t *testing.T) { checkListener41(t, tc.conf, tc.want) })
	}
}

func TestR41HTTPGate(t *testing.T) {
	const script = "scripts/http-gate.py"
	for _, path := range []string{"docs/deployment.md", "docs/verification/r40-soak.txt"} {
		if !strings.Contains(fileR39(t, path), "python3 -I "+script+" ") {
			t.Errorf("missing in-tree replay command in %s", path)
		}
	}
	path := filepath.Join("../..", script)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0111 == 0 {
		t.Fatalf("need executable HTTP gate: %v", err)
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is needed to self-test the HTTP gate")
	}
	for _, tc := range []struct {
		arg, want string
		code      int
	}{
		{"--self-test", "HTTP gate self-test passed", 0},
		{"--help", "LOCAL_IMAGE", 0},
		{"https://example.test", "usage:", 2},
		{"--privileged", "usage:", 2},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), python, "-I", "-O", path, tc.arg)
			cmd.Env = []string{"PATH=" + t.TempDir()}
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code || !bytes.Contains(out, []byte(tc.want)) {
				t.Fatalf("HTTP gate %q: %v %s", tc.arg, err, out)
			}
		})
	}
}
