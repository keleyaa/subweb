package ctl

import (
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Decode steps instead of searching for variables or file globs in comments,
// a different job, or a step that cannot supply the packaging environment.
type releaseStep43 struct {
	Name, ID, Run, Uses, Shell string
	If                         string `yaml:"if"`
	ContinueOnError            string `yaml:"continue-on-error"`
	Env, With                  map[string]string
	Overrides                  map[string]any `yaml:",inline"`
}

type releaseJob44 struct {
	Name      string
	Runner    string `yaml:"runs-on"`
	Steps     []releaseStep43
	Overrides map[string]any `yaml:",inline"`
}

// Normalize just the dotted references in this workflow. Interior edits
// to identifiers, expressions and extra operations still fail the allowlist.
var releaseRef44 = regexp.MustCompile(`\$\{\{[ \t]*([a-z_]+(?:\.[a-z_]+)+)[ \t]*\}\}`)

func releaseRefs44(text string) string {
	return releaseRef44.ReplaceAllString(text, `$${{ $1 }}`)
}

var quotedWord44 = regexp.MustCompile(`^(?:'[A-Za-z0-9_./-]+'|"[A-Za-z0-9_./-]+")$`)

// Unquoted redirection prefixes must remain attached to their operator.
// For example, 2>>file and 2 >>file do not send the same stream to file.
var releaseFD46 = regexp.MustCompile(`^(?:[0-9]+|\{[a-zA-Z_][a-zA-Z_0-9]*\})$`)

// Only fold ASCII separators outside quotes and whole literal arguments.
// Preserve quote boundaries for expansion, globbing, braces, substitutions
// and control words. This check never executes the supplied workflow.
func releaseLine44(line string) string {
	const operators = "<>&|"
	var words []string
	for i := 0; i < len(line); {
		switch line[i] {
		case ' ', '\t':
			i++
			continue
		case '<', '>', '&', '|':
			// Keep adjacent operators intact: >> is different from > >.
			start := i
			for i < len(line) && strings.IndexByte(operators, line[i]) >= 0 {
				i++
			}
			words = append(words, line[start:i])
			continue
		case ';', ')':
			if len(words) == 0 {
				return line
			}
			words[len(words)-1] += line[i : i+1]
			i++
			continue
		}
		start := i
		var quote byte
		for i < len(line) {
			c := line[i]
			if c == '\\' && quote != '\'' && i+1 < len(line) {
				i += 2
				continue
			}
			if quote != 0 {
				if c == quote {
					quote = 0
				}
			} else if c == '"' || c == '\'' {
				quote = c
			} else if c == ' ' || c == '\t' || c == ';' || c == ')' || strings.IndexByte(operators, c) >= 0 {
				break
			}
			i++
		}
		word := line[start:i]
		if i < len(line) && (line[i] == '>' || line[i] == '<') && releaseFD46.MatchString(word) {
			// No command in the allowlist redirects a named or numbered fd.
			return line
		}
		if quotedWord44.MatchString(word) {
			literal := word[1 : len(word)-1]
			switch literal {
			case "for", "in", "do", "done", "arch", "script":
			default:
				word = literal
			}
		}
		words = append(words, word)
	}
	return strings.Join(words, " ")
}

func releaseImage44(step releaseStep43) bool {
	in := step.With
	if step.Run != "" || step.Shell != "" || len(step.Env) != 0 ||
		len(in) != 5 || in["context"] != "." || in["push"] != "true" ||
		strings.TrimSpace(in["build-args"]) != "VERSION=${{ github.ref_name }}" ||
		strings.TrimSpace(in["tags"]) != "${{ steps.tags.outputs.tags }}" {
		return false
	}
	platforms := strings.Split(strings.ReplaceAll(strings.TrimSpace(in["platforms"]), "\n", ","), ",")
	for i, p := range platforms {
		platforms[i] = strings.TrimSpace(p)
	}
	slices.Sort(platforms)
	return slices.Equal(platforms, []string{"linux/amd64", "linux/arm64"})
}

func singleReleaseCommand44(step releaseStep43, expected string) bool {
	if step.Uses != "" || step.Shell != "" && step.Shell != "bash" || len(step.Env)+len(step.With) != 0 {
		return false
	}
	lines, ok := releaseLines45(step.Run)
	return ok && len(lines) == 1 && lines[0] == expected
}

// Join only escaped newlines, keeping separators on both sides. Comments
// cannot continue, and YAML block scalars can have a final empty line.
// GitHub expressions are evaluated before Bash, so splitting one is unsafe.
func releaseLines45(run string) ([]string, bool) {
	var commands []string
	var continued strings.Builder
	pending := false
	for raw := range strings.SplitSeq(run, "\n") {
		trimmed := strings.TrimLeft(raw, " \t")
		prefix, more := strings.CutSuffix(raw, "\\")
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			if pending || more {
				return nil, false
			}
			continue
		}
		continued.WriteString(prefix)
		pending = more
		if more {
			text := continued.String()
			if strings.HasSuffix(prefix, "\\") || strings.Count(text, "'")%2 != 0 ||
				strings.LastIndex(text, "${{") > strings.LastIndex(text, "}}") {
				return nil, false
			}
			continue
		}
		commands = append(commands, releaseLine44(continued.String()))
		continued.Reset()
	}
	return commands, !pending
}

// This is the complete ordered release contract. Pin the reviewed revisions,
// not just the shape of a SHA. Producers with equivalent spellings have their
// own command/input checks below. No workflow or mutated step is executed.
const (
	packStep45    = "Build cross-platform binaries and deployment bundles"
	publishStep45 = "Publish GitHub Release"
)

var releaseSteps45 = []releaseStep43{
	{Uses: "actions/checkout@11d5960a326750d5838078e36cf38b85af677262"},
	{Uses: "actions/setup-node@49933ea5288caeca8642d1e84afbd3f7d6820020", With: map[string]string{"node-version": "24", "cache": "npm"}},
	{Uses: "actions/setup-go@40f1582b2485089dde7abd97c1529aa768e1baff", With: map[string]string{"go-version-file": "go.mod", "cache": "true"}},
	{Name: "Verify frontend and Go tests", Run: `npm ci
npm run typecheck
npm test
npm run build
test -s internal/webui/dist/index.html
go vet ./...
go vet ./scripts/testdata/redis-verify.go
go test -race -count=1 ./...`},
	{Name: "Check browser and Redis gates offline", Run: `node scripts/browser-gate.mjs --self-test
python3 -I scripts/redis-gate.py --self-test
python3 -I -O scripts/testdata/test_redis_gate.py`},
	{Name: "Verify deployment templates", Run: `bash scripts/verify-deployment.sh
bash scripts/verify-deployment-selftest.sh`},
	{Name: "Normalize lowercase GHCR repository name", ID: "meta", Run: `echo "repo=${GITHUB_REPOSITORY,,}" >> "$GITHUB_OUTPUT"`},
	{Name: "Classify release tag", ID: "tags", Run: `bash scripts/release-tags.sh "$GITHUB_REF_NAME" "${{ steps.meta.outputs.repo }}" >> "$GITHUB_OUTPUT"`},
	{Name: "Set up Docker Buildx", Uses: "docker/setup-buildx-action@8d2750c68a42422c14e847fe6c8ac0403b4cbd6f"},
	{Name: "Verify the native container before publishing", Run: `docker buildx build --load --platform linux/amd64 \
  --build-arg "VERSION=$GITHUB_REF_NAME" -t subweb:release-smoke .
bash scripts/smoke-container.sh subweb:release-smoke`},
	{Name: "Log in to GHCR", Uses: "docker/login-action@c94ce9fb468520275223c153574b00df6fe4bcc9",
		With: map[string]string{"registry": "ghcr.io", "username": "${{ github.actor }}", "password": "${{ secrets.GITHUB_TOKEN }}"}},
	{Name: "Build and push multi-arch image", ID: "docker", Uses: "docker/build-push-action@10e90e3645eae34f1e60eeb005ba3a3d33f178e8"},
	{Name: packStep45, Shell: "bash", Env: map[string]string{"RELEASE_VERSION": "${{ github.ref_name }}", "IMAGE_REPOSITORY": "${{ steps.meta.outputs.repo }}", "IMAGE_DIGEST": "${{ steps.docker.outputs.digest }}"}},
	{Name: publishStep45, Uses: "softprops/action-gh-release@3bb12739c298aeb8a4eeaf626c5b8d85266b0e65"},
}

func releaseWorkflow43(workflow string) bool {
	var config struct {
		Name        string
		On          map[string]map[string][]string `yaml:"on"`
		Permissions map[string]string
		Jobs        map[string]releaseJob44
	}
	dec := yaml.NewDecoder(strings.NewReader(workflow))
	dec.KnownFields(true)
	if dec.Decode(&config) != nil || dec.Decode(new(yaml.Node)) != io.EOF || config.Name != "Release" ||
		len(config.On) != 1 || len(config.On["push"]) != 1 || !slices.Equal(config.On["push"]["tags"], []string{"v*.*.*"}) ||
		!maps.Equal(config.Permissions, map[string]string{"contents": "write", "packages": "write"}) || len(config.Jobs) != 1 {
		return false
	}
	job := config.Jobs["release"]
	if job.Name != "" || job.Runner != "ubuntu-latest" || len(job.Overrides) != 0 || len(job.Steps) != len(releaseSteps45) {
		return false
	}
	for i, step := range job.Steps {
		want := releaseSteps45[i]
		if step.Name != want.Name || step.ID != want.ID || step.Uses != want.Uses || len(step.Overrides) != 0 || step.If != "" || step.ContinueOnError != "" {
			return false
		}
		step.Run = releaseRefs44(step.Run)
		for _, fields := range []map[string]string{step.Env, step.With} {
			for k, v := range fields {
				fields[k] = releaseRefs44(v)
			}
		}
		if !maps.Equal(step.Env, want.Env) {
			return false
		}
		if step.ID == "meta" || step.ID == "tags" {
			if !singleReleaseCommand44(step, want.Run) {
				return false
			}
			continue
		}
		if step.Shell != want.Shell {
			return false
		}
		switch {
		case step.ID == "docker":
			if !releaseImage44(step) {
				return false
			}
		case step.Name == packStep45:
			if len(step.With) != 0 || !releaseCommands43(step.Run) {
				return false
			}
		case step.Name == publishStep45:
			if step.Run != "" || len(step.With) != 3 || step.With["prerelease"] != "${{ steps.tags.outputs.prerelease }}" ||
				step.With["generate_release_notes"] != "true" || !publishedAssets43(step.With["files"]) {
				return false
			}
		default:
			if !maps.Equal(step.With, want.With) || strings.TrimSuffix(step.Run, "\n") != want.Run {
				return false
			}
		}
	}
	return true
}

func publishedAssets43(files string) bool {
	// Use symbolic versioned names so an accidental fixed tag cannot pass.
	required := []string{"SHA256SUMS.txt", "images.env"}
	for _, arch := range []string{"amd64", "arm64"} {
		required = append(required, "subweb-linux-"+arch, "subweb-${{ github.ref_name }}-linux-"+arch+".tar.gz")
	}
	for raw := range strings.SplitSeq(files, "\n") {
		pattern := strings.TrimSpace(raw)
		if pattern == "" {
			continue
		}
		if !strings.HasPrefix(pattern, "release-assets/") || strings.Contains(pattern, "..") {
			return false
		}
		if _, err := path.Match(pattern, ""); err != nil {
			return false
		}
		required = slices.DeleteFunc(required, func(file string) bool {
			ok, _ := path.Match(pattern, "release-assets/"+file)
			return ok
		})
	}
	return len(required) == 0
}

// Check the dependency order of the two loops, the file set in each
// independent copy/verification phase, and the final checksum scope. This
// is a small allowlist for the repository's Bash step, not a shell executor.
func releaseCommands43(run string) bool {
	commands, ok := releaseLines45(run)
	commands = slices.DeleteFunc(commands, func(cmd string) bool { return cmd == "set -euo pipefail" })
	if !ok || len(commands) < 4 {
		return false
	}
	// Independent commands within a phase may be reordered. Missing,
	// duplicated and extra operations must still fail the contract.
	phase := func(expected ...string) bool {
		if len(commands) < len(expected) {
			return false
		}
		for i, line := range expected {
			expected[i] = releaseLine44(line)
		}
		current := commands[:len(expected)]
		commands = commands[len(expected):]
		slices.Sort(current)
		slices.Sort(expected)
		return slices.Equal(current, expected)
	}
	if !phase("mkdir -p release-assets") ||
		!phase(`printf 'SUBWEB_IMAGE=ghcr.io/%s@%s\n' "$IMAGE_REPOSITORY" "$IMAGE_DIGEST" > release-assets/images.env`) {
		return false
	}
	arches := strings.Split(strings.TrimSuffix(strings.TrimPrefix(commands[0], "for arch in "), "; do"), " ")
	if !strings.HasPrefix(commands[0], "for arch in ") || !strings.HasSuffix(commands[0], "; do") ||
		len(arches) != 2 || !slices.Contains(arches, "amd64") || !slices.Contains(arches, "arm64") {
		return false
	}
	commands = commands[1:]
	const scripts = "scripts/{verify-deployment.sh,verify-deployment-selftest.sh,verify-nginx-r50.sh,release-tags.sh}"
	if !phase(`CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags="-s -w -X main.buildVersion=${RELEASE_VERSION}" -o "release-assets/subweb-linux-${arch}" ./cmd/subweb`) ||
		!phase(`bundle_dir="$(mktemp -d "$RUNNER_TEMP/subweb-${arch}.XXXXXXXX")"`) ||
		!phase(`mkdir -p "$bundle_dir/deploy" "$bundle_dir/docs" "$bundle_dir/scripts"`) ||
		!phase(
			`cp "release-assets/subweb-linux-${arch}" "$bundle_dir/subweb"`,
			`cp compose.yaml .env.example LICENSE "$bundle_dir/"`,
			`cp `+scripts+` "$bundle_dir/scripts/"`,
			`cp release-assets/images.env "$bundle_dir/deploy/images.env"`,
			`cp -R deploy/nginx deploy/systemd "$bundle_dir/deploy/"`,
			`cp docs/{architecture,configuration,deployment,operations}.md "$bundle_dir/docs/"`,
			`sed -E 's|<img .*alt="([^"]*)">|\1|; s|href="docs/README.md"|href="#文档索引"|; /docs\/README\.md/d' README.md > "$bundle_dir/README.md"`,
			`archive="release-assets/subweb-${RELEASE_VERSION}-linux-${arch}.tar.gz"`,
		) || !phase(`tar -C "$bundle_dir" -czf "$archive" .`) ||
		!phase(
			`tar -tzf "$archive" | grep -Fx './LICENSE'`,
			`tar -tzf "$archive" | grep -Fx './scripts/verify-deployment.sh'`,
			`tar -xOzf "$archive" ./LICENSE | cmp - LICENSE`,
			`check_dir="$(mktemp -d "$RUNNER_TEMP/check-${arch}.XXXXXXXX")"`,
		) || !phase(`tar -xzf "$archive" -C "$check_dir" ./scripts`) ||
		!phase(`for script in `+scripts+`; do`) ||
		!phase(`test -x "$check_dir/$script"`, `cmp "$script" "$check_dir/$script"`) ||
		!phase("done", "done") || len(commands) != 1 {
		return false
	}
	args, ok := strings.CutPrefix(commands[0], "(cd release-assets && sha256sum ")
	if !ok {
		return false
	}
	inputs, ok := strings.CutSuffix(args, " > SHA256SUMS.txt)")
	names := strings.Split(inputs, " ")
	slices.Sort(names)
	return ok && slices.Equal(names, []string{"images.env", "subweb-*.tar.gz", "subweb-linux-*"})
}
