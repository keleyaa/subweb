package parser

import (
	"strings"
	"testing"
)

func TestR55RawSubscriptionBOMBudget(t *testing.T) {
	raw := []byte("\uFEFF\uFEFF{" + strings.Repeat("a,", maxYAMLFlowCommas+1) + "proxies: []}\n")
	if err := precheckYAML(t.Context(), raw); err == nil || err.Error() != "YAML structure too complex" {
		t.Fatalf("raw subscription did not exceed the YAML budget: %v", err)
	}
}

func TestR55RawSubscriptionBOMCompatibility(t *testing.T) {
	raw := []byte("\uFEFF\uFEFF{proxies: []}\n")
	if err := precheckYAML(t.Context(), raw); err != nil {
		t.Fatalf("precheck rejected a normal subscription with a stream BOM: %v", err)
	}
	if _, err := subscriptionYAML(t.Context(), raw, cleanSubscriptionBody(raw)); err != nil {
		t.Fatalf("subscription paste compatibility changed: %v", err)
	}
}
