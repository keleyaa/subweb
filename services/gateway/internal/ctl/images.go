package ctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	DefaultGHCRGatewayRepo      = "keleyaa/subweb"
	DefaultGHCRSubConverterRepo = "keleyaa/subweb-subconverter"
	DefaultGHCRBaseURL          = "https://ghcr.io"
)

var (
	semverTagPattern       = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	digestPattern          = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	immutableImagePattern  = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?(?::[0-9]+)?/)?(?:[a-z0-9]+(?:[._-][a-z0-9]+)*/)*[a-z0-9]+(?:[._-][a-z0-9]+)*@sha256:[0-9a-f]{64}$`)
	manifestAcceptMediaCSV = strings.Join([]string{
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v2+json",
	}, ", ")
)

// ImageSet holds the pinned immutable container images for a deployment.
type ImageSet struct {
	Gateway      string
	SubConverter string
	Linkvirel    string
	Redis        string
}

// ValidateImmutableImage ensures ref is a registry image pinned by @sha256:<64-hex> without a mutable tag.
func ValidateImmutableImage(ref string) error {
	if hasControlChars(ref) || strings.ContainsAny(ref, " \t\r\n") {
		return fmt.Errorf("image reference %q must not contain whitespace or control characters", ref)
	}
	if !immutableImagePattern.MatchString(ref) {
		return fmt.Errorf("image reference %q must use an immutable repository@sha256:<64-hex> digest", ref)
	}
	return nil
}

// ValidateSemverTag validates release version tags like v3.2.0.
func ValidateSemverTag(version string) error {
	if len(version) > 128 || !semverTagPattern.MatchString(version) {
		return fmt.Errorf("version %q must match vX.Y.Z", version)
	}
	return nil
}

// LoadLockedExternalImages loads Linkvirel and Redis immutable refs from deploy/versions.lock.json.
func LoadLockedExternalImages(lockPath string) (linkvirelImage, redisImage string, err error) {
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return "", "", fmt.Errorf("read version lock %s: %w", lockPath, err)
	}
	var lock struct {
		Services map[string]struct {
			Image struct {
				Reference string `json:"reference"`
				Digest    string `json:"digest"`
			} `json:"image"`
		} `json:"services"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return "", "", fmt.Errorf("parse version lock %s: %w", lockPath, err)
	}
	formatRef := func(name string) (string, error) {
		svc, ok := lock.Services[name]
		if !ok || svc.Image.Reference == "" || !digestPattern.MatchString(svc.Image.Digest) {
			return "", fmt.Errorf("version lock is missing valid image entry for %s", name)
		}
		repo := stripTagFromReference(svc.Image.Reference)
		full := repo + "@" + svc.Image.Digest
		if err := ValidateImmutableImage(full); err != nil {
			return "", err
		}
		return full, nil
	}
	linkvirelImage, err = formatRef("linkvirel")
	if err != nil {
		return "", "", err
	}
	redisImage, err = formatRef("redis")
	if err != nil {
		return "", "", err
	}
	return linkvirelImage, redisImage, nil
}

// LoadImagesEnv loads pinned images from a release bundle's deploy/images.env file.
func LoadImagesEnv(path string) (ImageSet, error) {
	values, err := ParseEnvFile(path)
	if err != nil {
		return ImageSet{}, err
	}
	set := ImageSet{
		Gateway:      values["SUBWEB_IMAGE"],
		SubConverter: values["SUBCONVERTER_IMAGE"],
		Linkvirel:    values["LINKVIREL_IMAGE"],
		Redis:        values["REDIS_IMAGE"],
	}
	for label, ref := range map[string]string{
		"SUBWEB_IMAGE":       set.Gateway,
		"SUBCONVERTER_IMAGE": set.SubConverter,
		"LINKVIREL_IMAGE":    set.Linkvirel,
		"REDIS_IMAGE":        set.Redis,
	} {
		if ref == "" {
			continue
		}
		if err := ValidateImmutableImage(ref); err != nil {
			return ImageSet{}, fmt.Errorf("%s in %s: %w", label, path, err)
		}
	}
	return set, nil
}

func stripTagFromReference(ref string) string {
	lastSlash := strings.LastIndexByte(ref, '/')
	lastColon := strings.LastIndexByte(ref, ':')
	if lastColon > lastSlash {
		return ref[:lastColon]
	}
	return ref
}

// OCIResolver resolves release tags on an OCI registry (GHCR) to immutable sha256 digests
// using standard HTTP requests without requiring Docker Buildx or the GitHub CLI.
type OCIResolver struct {
	BaseURL          string
	GatewayRepo      string
	SubConverterRepo string
	HTTPClient       *http.Client
}

// NewGHCRResolver returns an OCIResolver pointed at GHCR.
func NewGHCRResolver() *OCIResolver {
	return &OCIResolver{
		BaseURL:          DefaultGHCRBaseURL,
		GatewayRepo:      DefaultGHCRGatewayRepo,
		SubConverterRepo: DefaultGHCRSubConverterRepo,
		HTTPClient:       &http.Client{Timeout: 15 * time.Second},
	}
}

// ResolveRelease resolves both Gateway and SubConverter immutable digests for a vX.Y.Z tag.
func (r *OCIResolver) ResolveRelease(ctx context.Context, version string) (gatewayImage, subconverterImage string, err error) {
	if err := ValidateSemverTag(version); err != nil {
		return "", "", err
	}
	gatewayDigest, err := r.resolveDigest(ctx, r.GatewayRepo, version)
	if err != nil {
		return "", "", fmt.Errorf("resolve gateway %s: %w", version, err)
	}
	subconverterDigest, err := r.resolveDigest(ctx, r.SubConverterRepo, version)
	if err != nil {
		return "", "", fmt.Errorf("resolve subconverter %s: %w", version, err)
	}
	host := strings.TrimPrefix(strings.TrimPrefix(r.BaseURL, "https://"), "http://")
	host = strings.TrimRight(host, "/")
	gatewayImage = fmt.Sprintf("%s/%s@%s", host, r.GatewayRepo, gatewayDigest)
	subconverterImage = fmt.Sprintf("%s/%s@%s", host, r.SubConverterRepo, subconverterDigest)
	return gatewayImage, subconverterImage, nil
}

func (r *OCIResolver) resolveDigest(ctx context.Context, repo, tag string) (string, error) {
	client := r.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	baseURL := strings.TrimRight(r.BaseURL, "/")
	token, err := r.fetchAnonymousToken(ctx, client, baseURL, repo)
	if err != nil {
		return "", err
	}

	manifestURL := fmt.Sprintf("%s/v2/%s/manifests/%s", baseURL, repo, tag)
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, manifestURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", manifestAcceptMediaCSV)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("registry returned HTTP %d for %s:%s", resp.StatusCode, repo, tag)
	}
	digest := strings.TrimSpace(resp.Header.Get("Docker-Content-Digest"))
	if !digestPattern.MatchString(digest) {
		return "", errors.New("registry response did not include a valid Docker-Content-Digest")
	}
	return digest, nil
}

func (r *OCIResolver) fetchAnonymousToken(ctx context.Context, client *http.Client, baseURL, repo string) (string, error) {
	tokenURL := fmt.Sprintf("%s/token?scope=repository:%s:pull", baseURL, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("registry token request returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", fmt.Errorf("decode registry token: %w", err)
	}
	return payload.Token, nil
}
