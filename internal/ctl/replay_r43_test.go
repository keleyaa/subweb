package ctl

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestR43RedisGate(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	cmd := exec.CommandContext(t.Context(), python, "-I", "-O", "../../scripts/testdata/test_redis_gate.py")
	cmd.Env = []string{"PATH=" + t.TempDir(), "DOCKER_HOST=tcp://example.test:2375"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Redis gate offline checks: %v\n%s", err, out)
	}
}

func requireWorkflowCommands43(t *testing.T, commands ...string) {
	t.Helper()
	for _, w := range []struct{ name, job string }{{"ci", "verify"}, {"release", "release"}} {
		var config struct {
			Jobs map[string]struct{ Steps []releaseStep43 }
		}
		if err := yaml.Unmarshal([]byte(fileR39(t, ".github/workflows/"+w.name+".yml")), &config); err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, step := range config.Jobs[w.job].Steps {
			if step.If != "" || step.ContinueOnError != "" {
				continue
			}
			for line := range strings.SplitSeq(step.Run, "\n") {
				lines = append(lines, strings.TrimSpace(line))
			}
		}
		for _, cmd := range commands {
			if !slices.Contains(lines, cmd) {
				t.Errorf("%s missing %q", w.name, cmd)
			}
		}
	}
}

func TestR43VerifierWorkflow(t *testing.T) {
	requireWorkflowCommands43(t, "go vet ./scripts/testdata/redis-verify.go")
}

func TestR43ReleaseGates(t *testing.T) {
	requireWorkflowCommands43(t, "node scripts/browser-gate.mjs --self-test", "python3 -I scripts/redis-gate.py --self-test", "python3 -I -O scripts/testdata/test_redis_gate.py")
	doc := fileR39(t, "docs/deployment.md")
	_, section, ok := strings.Cut(doc, "## 4. 从源码复验浏览器与 Redis 迁移")
	checklist, _, end := strings.Cut(section, "## 5.")
	if !ok || !end {
		t.Fatal("missing browser and Redis release checklist")
	}
	if !redisPin44(fileR39(t, "scripts/redis-gate.py"), checklist) {
		t.Error("Redis pull does not match the full pinned image")
	}
	for _, item := range []string{"发布负责人", "打标签前", "不得发布", "候选提交", "Chrome", "Redis", "镜像摘要", "node scripts/browser-gate.mjs\n", "python3 -I scripts/redis-gate.py subweb:", "docker pull redis:7-bookworm@sha256:"} {
		if !strings.Contains(checklist, item) {
			t.Errorf("release checklist missing %q", item)
		}
	}
}

func TestR43SoakCounters(t *testing.T) {
	if !soak43.matches(fileR39(t, "docs/verification/r43-soak.txt"), fileR39(t, "scripts/http-gate.py")) {
		t.Error("R43 soak samples, counters or HTTP workload changed")
	}
	for _, name := range []string{"docs/verification/r42-soak.txt", "docs/deployment.md"} {
		text := fileR39(t, name)
		for _, term := range []string{"59,999", "MATCH", "300 秒", "小规则", "conversions", "转换总数", "60000-rule-conversions", "大规则转换次数"} {
			if !strings.Contains(text, term) {
				t.Errorf("%s missing workload detail %q", name, term)
			}
		}
	}
}
