package ctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Only infer a proxy for a fresh installation. Reinitializing an installed
// service must preserve the operator's decision to disable forwarding.
func (opts *InitOptions) setProxyDefault(ctx context.Context, existing map[string]string) error {
	if opts.TrustedProxyCIDRSet || opts.TrustedProxyCIDR != "" {
		return nil
	}
	opts.TrustedProxyCIDR = existing["TRUSTED_PROXY_CIDR"]
	if opts.TrustedProxyCIDR != "" {
		return nil
	}
	if _, err := NormalizeImmutableImage(existing["SUBWEB_IMAGE"]); err == nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(opts.WorkDir, "compose.yaml")); errors.Is(err, os.ErrNotExist) {
		opts.TrustedProxyCIDR = "127.0.0.1/32"
		return nil
	} else if err != nil {
		return fmt.Errorf("check compose.yaml: %w", err)
	}
	project := existing["COMPOSE_PROJECT_NAME"]
	if project == "" {
		project = "subweb"
	}
	runner := opts.Runner
	if runner == nil {
		runner = ExecRunner{}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	const format = `{{.Driver}} {{index .Labels "com.docker.compose.project"}} {{index .Labels "com.docker.compose.network"}} {{json .IPAM.Config}}`
	var buf bytes.Buffer
	err := runner.Run(ctx, CommandSpec{Dir: opts.WorkDir, Name: "docker", Env: sanitizedEnv(), Stdout: &buf, Stderr: io.Discard,
		Args: []string{"network", "inspect", "--format", format, "--", project + "_default"}})
	addr := composeGateway(buf.String(), project)
	if err != nil || !addr.IsValid() || !opts.ownsComposeProject(ctx, runner, project) {
		return errors.New("cannot determine Compose bridge gateway; supply --trusted-proxy-cidr with the verified proxy address (/32 or /128), or pass --trusted-proxy-cidr '' to disable forwarding for initial setup")
	}
	opts.TrustedProxyCIDR = netip.PrefixFrom(addr, addr.BitLen()).String()
	fmt.Fprintf(opts.Stderr, "Detected Compose bridge gateway %s for TRUSTED_PROXY_CIDR. Run doctor and verify after starting the service.\n", opts.TrustedProxyCIDR)
	return nil
}

// A legacy installation in a different directory can have the very same
// project and network labels. Do not infer trust from the name alone.
func (opts *InitOptions) ownsComposeProject(ctx context.Context, runner Runner, project string) bool {
	var buf bytes.Buffer
	const format = `{{.Label "com.docker.compose.project.working_dir"}}`
	if err := runner.Run(ctx, CommandSpec{Dir: opts.WorkDir, Name: "docker", Env: sanitizedEnv(), Stdout: &buf, Stderr: io.Discard,
		Args: []string{"ps", "--all", "--filter", "label=com.docker.compose.project=" + project, "--format", format}}); err != nil {
		return false
	}
	here, err := os.Stat(opts.WorkDir)
	if err != nil || buf.Len() == 0 {
		return false
	}
	for owner := range strings.SplitSeq(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		if !filepath.IsAbs(owner) {
			return false
		}
		info, err := os.Stat(owner)
		if err != nil || !os.SameFile(info, here) {
			return false
		}
	}
	return true
}

func composeGateway(output, project string) netip.Addr {
	var invalid, v4, v6 netip.Addr
	data, ok := strings.CutPrefix(strings.TrimSpace(output), "bridge "+project+" default ")
	var networks []struct{ Gateway, Subnet string }
	if !ok || json.Unmarshal([]byte(data), &networks) != nil {
		return invalid
	}
	for _, network := range networks {
		addr, err := netip.ParseAddr(network.Gateway)
		prefix, perr := netip.ParsePrefix(network.Subnet)
		if err != nil || perr != nil || !prefix.Contains(addr) || !addr.IsGlobalUnicast() || addr.Is4In6() {
			return invalid
		}
		target := &v6
		if addr.Is4() {
			target = &v4
		}
		if target.IsValid() && *target != addr {
			return invalid
		}
		*target = addr
	}
	// compose.yaml publishes on IPv4 loopback, including for dual-stack networks.
	if v4.IsValid() {
		return v4
	}
	return v6
}
