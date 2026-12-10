package integrations

import (
	"errors"
	"fmt"
	"net"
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

// CheckServerListUnmanagedServers refuses an update that would remove a server
// added outside Terraform (for example by an IP manager in the Adaptive UI).
// The provider has no refresh, so such a server never shows up in a plan and
// the wholesale update would silently drop it. A server that Terraform applied
// before (previous) and HCL no longer lists is an intended removal.
func CheckServerListUnmanagedServers(desired []byte, current map[string]interface{}, previous []string) error {
	var desiredCfg map[string]interface{}
	if err := yaml.Unmarshal(desired, &desiredCfg); err != nil {
		return err
	}
	desiredTargets, err := serverListTargetList(desiredCfg["targets"])
	if err != nil {
		return err
	}
	currentTargets, err := serverListTargetList(current["targets"])
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, a := range append(ServerListAddresses(desiredCfg["hosts"], desiredTargets), previous...) {
		known[a] = true
	}
	var unmanaged []string
	for _, a := range ServerListAddresses(current["hosts"], currentTargets) {
		if !known[a] {
			unmanaged = append(unmanaged, a)
		}
	}
	if len(unmanaged) > 0 {
		return fmt.Errorf("refusing to update server group: it has servers that are not in Terraform (%s), probably added in the Adaptive UI, and the update would remove them. Add them to `ssh_targets` (or `hosts`), or remove them in the Adaptive UI first", strings.Join(unmanaged, ", "))
	}
	return nil
}

// ServerListAddressesFromSchemaValues returns the addresses for raw `hosts`
// and `ssh_targets` values as stored in Terraform state.
func ServerListAddressesFromSchemaValues(hosts, targets interface{}) []string {
	var lines []string
	if list, ok := hosts.([]interface{}); ok {
		for _, h := range list {
			if s, ok := h.(string); ok {
				lines = append(lines, s)
			}
		}
	}
	list, _ := targets.([]interface{})
	return ServerListAddresses(strings.Join(lines, "\n"), list)
}

// serverListTargetList accepts targets as the backend stores them (a YAML
// string) or as an already decoded list.
func serverListTargetList(v interface{}) ([]interface{}, error) {
	switch t := v.(type) {
	case nil:
		return nil, nil
	case []interface{}:
		return t, nil
	case string:
		if strings.TrimSpace(t) == "" {
			return nil, nil
		}
		var list []interface{}
		if err := yaml.Unmarshal([]byte(t), &list); err != nil {
			return nil, fmt.Errorf("refusing to update server group: could not parse its current targets: %w", err)
		}
		return list, nil
	}
	return nil, fmt.Errorf("refusing to update server group: unexpected targets format %T", v)
}

func stringKeyed(v interface{}) map[string]interface{} {
	switch m := v.(type) {
	case map[string]interface{}:
		return m
	case map[interface{}]interface{}:
		out := make(map[string]interface{}, len(m))
		for k, val := range m {
			out[fmt.Sprint(k)] = val
		}
		return out
	}
	return nil
}

// ServerListAddresses returns normalized host:port addresses for a group's
// hosts (newline or comma separated, optional user@ and :port) and targets,
// matching how the Adaptive backend lists a group's servers.
func ServerListAddresses(hosts interface{}, targets []interface{}) []string {
	var out []string
	add := func(host, port string) {
		host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if host == "" {
			return
		}
		if port == "" || port == "0" {
			port = "22"
		}
		out = append(out, net.JoinHostPort(host, port))
	}
	if s, ok := hosts.(string); ok {
		for _, line := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == ',' }) {
			line = strings.TrimSpace(line)
			if at := strings.LastIndexByte(line, '@'); at >= 0 {
				line = line[at+1:]
			}
			if h, p, err := net.SplitHostPort(line); err == nil {
				add(h, p)
			} else {
				add(strings.Trim(line, "[]"), "")
			}
		}
	}
	for _, t := range targets {
		m := stringKeyed(t)
		host, _ := m["host"].(string)
		port := ""
		if m["port"] != nil {
			port = fmt.Sprint(m["port"])
		}
		add(host, port)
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
	// The read API returns targets as the stored YAML string.
	currentTargets, err := serverListTargetList(current["targets"])
	if err != nil {
		return nil, err
	}
	for _, t := range currentTargets {
		if m := stringKeyed(t); m != nil && (m["users"] != nil || m["teams"] != nil || m["denyAll"] == true) {
			return nil, errors.New("refusing to update server group: a target has its own users, teams or deny-all setting, which Terraform cannot carry over and would remove. Move that access to the group-level `users`/`teams`, or manage this group in the Adaptive UI")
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
