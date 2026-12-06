package conversion

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"

	"go.yaml.in/yaml/v3"
)

var overlayDomain = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

type overlayChanges struct {
	Duplicates int `json:"duplicates"`
	RulesAdded int `json:"rulesAdded"`
}

func applyMihomoOverlay(input profile, direct string, dedupe bool) (profile, overlayChanges, error) {
	if input.family != "mihomo" || input.kind != "mihomo" || input.root == nil || hasKey(input.root, "rule-providers", "sub-rules", "proxy-providers", "Rule", "Proxy", "Proxy Group") {
		return profile{}, overlayChanges{}, errors.New("native profile was not recognized")
	}
	rules, ok := input.root["rules"].([]any)
	if !ok || len(rules) == 0 {
		return profile{}, overlayChanges{}, errors.New("native profile must contain rules")
	}
	for _, rule := range rules {
		if _, ok := rule.(string); !ok {
			return profile{}, overlayChanges{}, errors.New("native profile has unrecognized rules")
		}
	}
	output := input
	output.root = make(map[string]any, len(input.root))
	for key, value := range input.root {
		output.root[key] = value
	}
	var change overlayChanges
	if direct != "" {
		if len(direct) > 253 || !overlayDomain.MatchString(direct) {
			return profile{}, overlayChanges{}, errors.New("invalid direct domain")
		}
		rule := "DOMAIN," + direct + ",DIRECT"
		if rules[0] != rule {
			output.rules = append([]any{rule}, rules...)
			output.root["rules"] = output.rules
			change.RulesAdded = 1
		}
	}
	if dedupe && len(input.nodes) != 0 {
		seen := make(map[string]struct{})
		output.nodes = nil
		for _, node := range input.nodes {
			// Compare the entire configuration, including name. A different
			// label can be used by a rule or group and must not be removed.
			identity, err := json.Marshal(node)
			if err == nil && stringField(node, "name") != "" {
				key := string(identity)
				if _, exists := seen[key]; exists {
					change.Duplicates++
					continue
				}
				seen[key] = struct{}{}
			}
			output.nodes = append(output.nodes, node)
		}
		output.root["proxies"] = output.nodes
		output.nodeCount = intPointer(len(output.nodes))
	}
	return output, change, nil
}

func (service *Service) serveOverlay(response http.ResponseWriter, request *http.Request) {
	query, id := request.URL.Query(), request.Header.Get("X-Request-ID")
	if !validOverlayQuery(query) {
		service.writeProblem(response, id, http.StatusBadRequest, "invalid_request", 0)
		return
	}
	body, _, err := service.readRemoteSource(request.Context(), subscriptionItems(query.Get("url"))[0])
	if err != nil {
		service.writeError(response, id, err)
		return
	}
	output, _, err := applyMihomoOverlay(parseProfile(body), query.Get("direct"), query.Get("dedupe") == "1")
	if err != nil {
		service.writeProblem(response, id, http.StatusUnprocessableEntity, "invalid_request", 0)
		return
	}
	data, err := yaml.Marshal(output.root)
	if err != nil || len(data) > maxProfileBytes {
		service.writeProblem(response, id, http.StatusBadGateway, "upstream_error", 0)
		return
	}
	response.Header().Set("Content-Type", "application/yaml")
	response.Header().Set("Cache-Control", "no-store")
	_, _ = response.Write(data)
}
