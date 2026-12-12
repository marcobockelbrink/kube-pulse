package auth

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"sigs.k8s.io/yaml"
)

// IssuerConfig is one trusted OIDC issuer (e.g. Keycloak or Zitadel).
type IssuerConfig struct {
	// Name is a short, unique name used as prefix for RBAC users/groups
	// ("<name>:<sub>") and as host part of the device certificate SAN.
	Name string `json:"name"`
	// URL is the issuer URL (must be https).
	URL string `json:"url"`
	// Audience is the client ID that must be contained in the token's aud.
	Audience string `json:"audience"`
	// GroupsClaim names the claim holding groups (list) or roles (map keys).
	GroupsClaim string `json:"groupsClaim"`
	// EnrollACR optionally restricts device enrollment to tokens whose "acr"
	// claim is one of these values (e.g. MFA). Empty = no requirement.
	EnrollACR []string `json:"enrollAcr,omitempty"`
	// DPoP is "required" (default) or "optional": whether tokens must be
	// DPoP-bound (cnf.jkt, RFC 9449) to the device key. Use "optional" only
	// for issuers without DPoP support (e.g. Zitadel); a token that carries
	// cnf.jkt is checked either way.
	DPoP string `json:"dpop,omitempty"`
}

// validIssuerName is a strict allowlist: the name ends up in certificate
// SANs, RBAC user/group names and log lines.
var validIssuerName = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,61}[a-z0-9])?$`)

// reservedIssuerName belongs to the invitation login path: its RBAC users are
// "invite:<person>", so no OIDC issuer may use it as prefix.
const reservedIssuerName = "invite"

type issuersFile struct {
	Issuers []IssuerConfig `json:"issuers"`
}

// LoadIssuers reads and validates the issuer list from a YAML file.
// An empty list is an error unless allowEmpty is set (invitations enabled).
func LoadIssuers(path string, allowEmpty bool) ([]IssuerConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read OIDC issuers: %w", err)
	}
	var f issuersFile
	if err := yaml.UnmarshalStrict(data, &f); err != nil {
		return nil, fmt.Errorf("parse OIDC issuers %s: %w", path, err)
	}
	if len(f.Issuers) == 0 && !allowEmpty {
		return nil, fmt.Errorf("OIDC issuers %s: no issuer configured", path)
	}
	seen, seenURL := map[string]bool{}, map[string]bool{}
	for i := range f.Issuers {
		c := &f.Issuers[i]
		switch {
		case c.Name == reservedIssuerName:
			return nil, fmt.Errorf("OIDC issuer #%d: name %q is reserved for invitations", i+1, c.Name)
		case !validIssuerName.MatchString(c.Name):
			return nil, fmt.Errorf("OIDC issuer #%d: name must match %s", i+1, validIssuerName)
		case seen[c.Name]:
			return nil, fmt.Errorf("OIDC issuer %q: duplicate name", c.Name)
		case seenURL[c.URL]:
			return nil, fmt.Errorf("OIDC issuer %q: duplicate url", c.Name)
		case !strings.HasPrefix(c.URL, "https://"):
			return nil, fmt.Errorf("OIDC issuer %q: url must start with https://", c.Name)
		case c.Audience == "":
			return nil, fmt.Errorf("OIDC issuer %q: audience must be set", c.Name)
		}
		if c.GroupsClaim == "" {
			c.GroupsClaim = "groups"
		}
		switch c.DPoP {
		case "":
			c.DPoP = DPoPRequired
		case DPoPRequired, DPoPOptional:
		default:
			return nil, fmt.Errorf("OIDC issuer %q: dpop must be %q or %q", c.Name, DPoPRequired, DPoPOptional)
		}
		seen[c.Name], seenURL[c.URL] = true, true
	}
	return f.Issuers, nil
}
