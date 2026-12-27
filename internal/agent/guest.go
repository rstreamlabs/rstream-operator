// See LICENSE file in the project root for license information.

package agent

import (
	"bytes"
	"io"
	"os"

	"github.com/rstreamlabs/rstream-go"
	"github.com/rstreamlabs/rstream-operator/internal/agentconfig"
	"gopkg.in/yaml.v3"
)

func guestPolicy(config agentconfig.GuestConfig) (*rstream.GuestAccess, error) {
	if config.PolicyFile == "" {
		return &rstream.GuestAccess{EmailDomains: config.EmailDomains, GoogleWorkspace: config.GoogleWorkspace, GitHubOrg: config.GitHubOrg, MicrosoftTenant: config.MicrosoftTenant, Until: config.Until}, nil
	}
	if config.PolicyFile != agentconfig.GuestPolicyPath || len(config.EmailDomains) > 0 || config.GoogleWorkspace != "" || config.GitHubOrg != "" || config.MicrosoftTenant != "" || config.Until != "" {
		return nil, rstream.ErrGuestPolicy
	}
	f, err := os.Open(config.PolicyFile)
	if err != nil {
		return nil, rstream.ErrGuestPolicy
	}
	defer f.Close()
	return decodeGuestPolicy(f)
}

// The projected key is the entire policy. Never resolve nested paths or expose decoder errors.
func decodeGuestPolicy(reader io.Reader) (*rstream.GuestAccess, error) {
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	defer clear(raw)
	if err != nil || len(raw) > limit {
		return nil, rstream.ErrGuestPolicy
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var root yaml.Node
	if dec.Decode(&root) != nil || dec.Decode(new(yaml.Node)) != io.EOF || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, rstream.ErrGuestPolicy
	}
	g := &rstream.GuestAccess{}
	fields := root.Content[0].Content
	seen := map[string]bool{}
	for i := 0; i < len(fields); i += 2 {
		key, node := fields[i].Value, fields[i+1]
		if seen[key] || fields[i].Kind != yaml.ScalarNode {
			return nil, rstream.ErrGuestPolicy
		}
		seen[key] = true
		if key == "emails" || key == "emailDomains" {
			if node.Kind != yaml.SequenceNode || len(node.Content) == 0 {
				return nil, rstream.ErrGuestPolicy
			}
			for _, item := range node.Content {
				if item.Kind != yaml.ScalarNode || item.Tag != "!!str" || item.Value == "" {
					return nil, rstream.ErrGuestPolicy
				}
				if key == "emails" {
					g.Emails = append(g.Emails, item.Value)
				} else {
					g.EmailDomains = append(g.EmailDomains, item.Value)
				}
			}
			continue
		}
		if node.Kind != yaml.ScalarNode || node.Value == "" || (node.Tag != "!!str" && !(key == "until" && node.Tag == "!!timestamp")) {
			return nil, rstream.ErrGuestPolicy
		}
		switch key {
		case "googleWorkspace":
			g.GoogleWorkspace = node.Value
		case "githubOrg":
			g.GitHubOrg = node.Value
		case "microsoftTenant":
			g.MicrosoftTenant = node.Value
		case "password":
			g.Password = node.Value
		case "until":
			g.Until = node.Value
		default:
			return nil, rstream.ErrGuestPolicy
		}
	}
	protocol := rstream.ProtocolHTTP
	if _, err := (rstream.TunnelProperties{Protocol: &protocol, Guest: g}).GuestMethod(); err != nil {
		return nil, rstream.ErrGuestPolicy
	}
	return g, nil
}
