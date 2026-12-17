package ctl

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestInitInvalidImageNeedsBridgeR33(t *testing.T) {
	for _, image := range []string{"subweb:v1.0.0", "bad@sha256:abc", imageR32} {
		dir := t.TempDir()
		for name, data := range map[string]string{".env": "SUBWEB_IMAGE=" + image + "\nSHORT_LINKS_ENABLED=false\n", "compose.yaml": "services: {}\n"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		runner := migrationTestRunner(func(_ context.Context, spec CommandSpec) error {
			if image == imageR32 {
				t.Fatal("unexpected probe on installed service")
			}
			out := `bridge subweb default [{"Gateway":"172.30.0.1","Subnet":"172.30.0.0/16"}]`
			if spec.Args[0] == "ps" {
				out = dir + "\n"
			}
			_, err := io.WriteString(spec.Stdout, out)
			return err
		})
		result, err := RunInit(t.Context(), InitOptions{WorkDir: dir, Runner: runner, AppDomain: "app.example", APIDomain: "api.example", GatewayImage: imageR32, PreserveShortLinks: true})
		if err != nil {
			t.Fatal(err)
		}
		env, err := ParseEnvFile(result.EnvFile)
		want := "172.30.0.1/32"
		if image == imageR32 {
			want = ""
		}
		if err != nil || env["TRUSTED_PROXY_CIDR"] != want || env["SUBWEB_IMAGE"] != imageR32 {
			t.Errorf("proxy=%q want %q, err=%v", env["TRUSTED_PROXY_CIDR"], want, err)
		}
	}
}
