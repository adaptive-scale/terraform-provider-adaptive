package integrations

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"gopkg.in/yaml.v2"
)

type ServerListIntegrationConfiguration struct {
	Version     string   `yaml:"version"`
	Name        string   `yaml:"name,omitempty"`
	Hosts       string   `yaml:"hosts,omitempty"`
	Targets     string   `yaml:"targets,omitempty"`
	DefaultUser string   `yaml:"user"`
	SshKey      string   `yaml:"sshKey"`
	Password    string   `yaml:"password"`
	Users       []string `yaml:"users,omitempty"`
	Teams       []string `yaml:"teams,omitempty"`
}

// ServerListTargetConfig mirrors the sshTarget entry parsed by
// inventorize-app/internal/service/integrations/serverlist/config/targets.go.
// The backend decodes with KnownFields and expects port as a string.
type ServerListTargetConfig struct {
	ID       string `yaml:"id"`
	Name     string `yaml:"name,omitempty"`
	Host     string `yaml:"host"`
	Port     string `yaml:"port,omitempty"`
	Username string `yaml:"username,omitempty"`
}

func SchemaToServerListIntegrationConfiguration(d *schema.ResourceData) (ServerListIntegrationConfiguration, error) {

	var hosts []string
	if _hosts, ok := d.GetOk("hosts"); ok {
		if _, ok = _hosts.([]interface{}); !ok {
			// TODO: instead attempting to parse, should we just error out?
			return ServerListIntegrationConfiguration{}, errors.New("could not parse hosts")
		} else {
			for _, __host := range _hosts.([]interface{}) {
				hosts = append(hosts, __host.(string))
			}
		}
	}

	hostsNSV := strings.Join(hosts, "\n")

	targets, err := serverListTargetsFromSchema(d)
	if err != nil {
		return ServerListIntegrationConfiguration{}, err
	}
	if targets != "" && hostsNSV != "" {
		return ServerListIntegrationConfiguration{}, errors.New("set either `hosts` or `ssh_targets` on a serverlist resource, not both")
	}

	var sshKey string
	if v, ok := d.GetOk("key"); ok {
		sshKey = v.(string)
	}

	var password string
	if v, ok := d.GetOk("password"); ok {
		password = v.(string)
	}

	var defaultUser string
	if v, ok := d.GetOk("default_user"); ok {
		defaultUser = v.(string)
	}

	// UpdateIntegration reads the resource name from the configuration blob.
	name, _ := d.Get("name").(string)

	return ServerListIntegrationConfiguration{
		Version:     "1",
		Name:        name,
		Hosts:       hostsNSV,
		Targets:     targets,
		SshKey:      sshKey,
		Password:    password,
		DefaultUser: defaultUser,
		Users:       stringList(d, "users"),
		Teams:       stringList(d, "teams"),
	}, nil
}

func serverListTargetsFromSchema(d *schema.ResourceData) (string, error) {
	raw, ok := d.GetOk("ssh_targets")
	if !ok {
		return "", nil
	}
	list := raw.([]interface{})
	seenIDs := make(map[string]bool, len(list))
	targets := make([]ServerListTargetConfig, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]interface{})
		if !ok {
			return "", errors.New("could not parse `ssh_targets` entry")
		}
		id := m["id"].(string)
		if seenIDs[id] {
			return "", fmt.Errorf("duplicate `ssh_targets` id %q: each target must have a unique id", id)
		}
		seenIDs[id] = true
		t := ServerListTargetConfig{
			ID:       id,
			Name:     m["name"].(string),
			Host:     m["host"].(string),
			Username: m["username"].(string),
		}
		if port := m["port"].(int); port != 0 {
			t.Port = strconv.Itoa(port)
		}
		targets = append(targets, t)
	}
	out, err := yaml.Marshal(targets)
	if err != nil {
		return "", fmt.Errorf("could not marshal `ssh_targets`: %w", err)
	}
	return string(out), nil
}

func stringList(d *schema.ResourceData, key string) []string {
	var out []string
	if v, ok := d.GetOk(key); ok {
		for _, s := range v.([]interface{}) {
			out = append(out, s.(string))
		}
	}
	return out
}

// serverListUIOwnedKeys are configuration keys the Adaptive UI manages on a
// server group. Terraform does not model them (except users/teams, which HCL
// may own), so an update must carry them over or it would wipe them.
var serverListUIOwnedKeys = []string{
	"users", "teams", "ipManagers", "ipManagerGroups", "ipRemoved", "hostAliases", "authorizations",
}

// MergeServerListUIOwnedKeys adds the UI-owned keys from the current
// configuration (as returned by the Terraform read API) to the desired YAML.
// Keys set in HCL (hclOwned) win. A UI-owned key that the read API withheld
// as redacted cannot be carried over, so the update fails rather than
// silently dropping access.
func MergeServerListUIOwnedKeys(desired []byte, current map[string]interface{}, redactedKeys []string, hclOwned map[string]bool) ([]byte, error) {
	redacted := map[string]bool{}
	for _, path := range redactedKeys {
		redacted[strings.SplitN(strings.SplitN(path, ".", 2)[0], "[", 2)[0]] = true
	}

	var blocked []string
	// `servers` (legacy per-server overrides) and `targets` (per-target access
	// or credentials) are replaced wholesale by HCL; refuse if they hold data
	// the read API hid from us.
	for _, key := range []string{"servers", "targets"} {
		if redacted[key] {
			blocked = append(blocked, key)
		}
	}
	for _, key := range serverListUIOwnedKeys {
		if redacted[key] && !hclOwned[key] {
			blocked = append(blocked, key)
		}
	}
	// sshKey/password are always withheld by the read API. If one is stored
	// but HCL sets none, the update would blank the group's SSH credentials.
	var desiredCfg map[string]interface{}
	if err := yaml.Unmarshal(desired, &desiredCfg); err != nil {
		return nil, err
	}
	for _, key := range []string{"sshKey", "password"} {
		if redacted[key] && desiredCfg[key] == "" {
			return nil, fmt.Errorf("refusing to update server group: it has a stored %s that Terraform would clear. Set the group's SSH credentials (`key` or `password`) in Terraform", key)
		}
	}

	if len(blocked) > 0 {
		return nil, fmt.Errorf("refusing to update server group: the current configuration has %s that the Adaptive Terraform read API returns redacted, and the update would remove them. Set them in Terraform, or upgrade Adaptive to a release where Terraform read returns server group access settings", strings.Join(blocked, ", "))
	}
	if servers, ok := current["servers"].([]interface{}); ok {
		for _, s := range servers {
			if m, ok := s.(map[string]interface{}); ok && (m["users"] != nil || m["teams"] != nil || m["denyAll"] == true) {
				return nil, errors.New("refusing to update server group: it has per-server access overrides in legacy `servers`, which the provider cannot carry over. Convert the group to targets in the Adaptive UI first")
			}
		}
	}
	// HCL replaces `targets` wholesale and cannot express per-target access,
	// so an update would silently drop access granted on a single target.
	if targets, ok := current["targets"].([]interface{}); ok {
		for _, t := range targets {
			if m, ok := t.(map[string]interface{}); ok && (m["users"] != nil || m["teams"] != nil || m["denyAll"] == true) {
				return nil, errors.New("refusing to update server group: a target has its own users, teams or deny-all setting, which Terraform cannot carry over and would remove. Move that access to the group-level `users`/`teams`, or manage this group in the Adaptive UI")
			}
		}
	}

	var out yaml.MapSlice
	if err := yaml.Unmarshal(desired, &out); err != nil {
		return nil, err
	}
	for _, key := range serverListUIOwnedKeys {
		if hclOwned[key] {
			continue
		}
		if v, ok := current[key]; ok && v != nil {
			out = append(out, yaml.MapItem{Key: key, Value: v})
		}
	}
	return yaml.Marshal(out)
}
