package parser

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

const (
	// A route with an array of suffixes takes two containers. Leave room
	// for 60,000 such routes and 5,000 outbounds with TLS options.
	maxJSONContainers    = 150_000
	maxJSONTokens        = 1_000_000
	maxDecodedJSONTokens = 350_000
)

var (
	errJSONStructure  = errors.New("JSON structure too complex")
	errNotSingBoxJSON = errors.New("not a sing-box JSON configuration")
)

// Scan the first JSON value without retaining a map of names or a copy of
// each field. The actual decoders still enforce unique keys and one value.
// Never skip a subtree: a single DNS array element can itself be very large.
func scanJSON(ctx context.Context, r io.Reader, probe *singBoxProbe) error {
	dec := jsontext.NewDecoder(subscriptionReader{ctx, r}, jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	containers, decodedContainers, decodedTokens := 0, 0, 0
	var fields jsonFieldCheck
	for tokens := 1; ; tokens++ {
		if tokens%1024 == 1 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		parent := dec.StackDepth()
		tok, err := dec.ReadToken()
		if err != nil {
			return err
		}
		// Invalid scalar outbounds/endpoints still reserve a tag and
		// diagnostic slot in the node passes. Charge each once, just
		// like an object, without charging the fields inside a node.
		kind := tok.Kind()
		if kind == '{' || kind == '[' || probe != nil && probe.inNodes && parent == 2 && kind != ']' {
			containers++
		}
		if kind == '{' || kind == '[' {
			if probe == nil || probe.inNodes || probe.inDNS {
				decodedContainers++
			}
		}
		if probe == nil && (containers > 64 || tokens > 512 || dec.StackDepth() > 8) {
			return errJSONStructure
		}
		if containers > maxJSONContainers || decodedContainers > 35000 || dec.StackDepth() > 64 || tokens > maxJSONTokens {
			return errJSONStructure
		}
		if probe != nil {
			if probe.inNodes || probe.inDNS {
				decodedTokens++
				if decodedTokens > maxDecodedJSONTokens {
					return errJSONStructure
				}
			}
			probe.observe(dec, tok, parent)
			if probe.outbounds && probe.dnsExceeded {
				return ir.ErrTooManyDNSPolicies
			}
		}
		if probe != nil && (!probe.inNodes || !probe.inNodeArray) {
			fields = jsonFieldCheck{}
		} else {
			if err := fields.token(tok, dec.StackDepth(), probe != nil); err != nil {
				return err
			}
		}
		if dec.StackDepth() == 0 {
			return nil
		}
	}
}

type singBoxProbe struct {
	outbounds, mihomo, endpoints, dns  bool
	inNodes, inDNS, inRules, inDomains bool
	inDNSObject, inNodeArray           bool
	dnsExceeded                        bool
	domains                            int
}

func (p *singBoxProbe) observe(dec *jsontext.Decoder, tok jsontext.Token, parent int) {
	const rulesDepth = 3 // root object, dns object, rules array
	depth, kind := dec.StackDepth(), tok.Kind()
	if depth == 1 && kind == '"' {
		if _, n := dec.StackIndex(1); n%2 == 1 {
			switch tok.String() {
			case "outbounds":
				p.outbounds = true
			case "proxies", "proxy-groups", "proxy-providers":
				p.mihomo = true
			case "endpoints":
				p.endpoints = true
			}
		}
	}
	if depth < 2 {
		p.inDNS, p.inNodes = false, false
	} else if parent == 1 && depth == 2 {
		path := dec.StackPointer()
		p.inDNS = path == "/dns"
		p.inNodes = path == "/outbounds" || path == "/endpoints"
		p.inDNSObject = p.inDNS && kind == '{'
		p.inNodeArray = p.inNodes && kind == '['
	}
	if !p.inDNS || !p.inDNSObject {
		return
	}
	if depth == 2 {
		p.inRules = false
		if _, n := dec.StackIndex(2); kind == '"' && n%2 == 1 {
			switch tok.String() {
			case "rules", "final":
				p.dns = true
			}
		}
	} else if depth == rulesDepth && kind == '[' {
		switch dec.StackPointer() {
		case "/dns/servers":
			p.dns = true
		case "/dns/rules":
			p.inRules = true
		}
	}
	if !p.inRules {
		return
	}
	if _, n := dec.StackIndex(rulesDepth); n > ir.MaxDNSPolicies {
		p.dnsExceeded = true
	}
	const domainsDepth = rulesDepth + 2
	if depth < domainsDepth {
		p.inDomains = false
	} else if depth == domainsDepth && kind == '[' {
		switch dec.StackPointer().LastToken() {
		case "domain", "domain_suffix", "domain_keyword":
			p.inDomains = true
		}
	}
	if p.inDomains && parent == domainsDepth {
		p.domains++
		if p.domains > ir.MaxDNSPolicies {
			p.dnsExceeded = true
		}
	}
}

func isSingBoxJSON(ctx context.Context, data []byte) (bool, error) {
	var p singBoxProbe
	if err := scanJSON(ctx, bytes.NewReader(data), &p); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		// A flow-style YAML mapping can also start with '{'.
		var syntax *jsontext.SyntacticError
		if errors.As(err, &syntax) {
			return false, nil
		}
		return false, err
	}
	// A Mihomo key may follow DNS, so defer DNS-specific errors until the
	// format is known. An explicit outbounds key always takes precedence.
	if !p.outbounds && (p.mihomo || !p.endpoints && !p.dns) {
		return false, nil
	}
	if p.dnsExceeded {
		return false, ir.ErrTooManyDNSPolicies
	}
	return true, nil
}
