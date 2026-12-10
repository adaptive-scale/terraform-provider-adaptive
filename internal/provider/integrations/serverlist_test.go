package integrations

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"gopkg.in/yaml.v2"
)

func serverListTestSchema() map[string]*schema.Schema {
	strList := func() *schema.Schema {
		return &schema.Schema{Type: schema.TypeList, Optional: true, Elem: &schema.Schema{Type: schema.TypeString}}
	}
	return map[string]*schema.Schema{
		"name":         {Type: schema.TypeString, Optional: true},
		"hosts":        strList(),
		"key":          {Type: schema.TypeString, Optional: true},
		"password":     {Type: schema.TypeString, Optional: true},
		"default_user": {Type: schema.TypeString, Optional: true},
		"users":        strList(),
		"teams":        strList(),
		"ssh_targets": {
			Type:     schema.TypeList,
			Optional: true,
			Elem: &schema.Resource{
				Schema: map[string]*schema.Schema{
					"id":       {Type: schema.TypeString, Required: true},
					"name":     {Type: schema.TypeString, Optional: true},
					"host":     {Type: schema.TypeString, Required: true},
					"port":     {Type: schema.TypeInt, Optional: true},
					"username": {Type: schema.TypeString, Optional: true},
				},
			},
		},
	}
}

func marshalServerList(t *testing.T, raw map[string]interface{}) (string, error) {
	t.Helper()
	d := schema.TestResourceDataRaw(t, serverListTestSchema(), raw)
	cfg, err := SchemaToServerListIntegrationConfiguration(d)
	if err != nil {
		return "", err
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), nil
}

func TestSchemaToServerListIntegrationConfiguration_HostsOnly(t *testing.T) {
	got, err := marshalServerList(t, map[string]interface{}{
		"name":         "group",
		"hosts":        []interface{}{"10.0.0.1", "admin@10.0.0.2:2222"},
		"default_user": "ubuntu",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "version: \"1\"\nname: group\nhosts: |-\n  10.0.0.1\n  admin@10.0.0.2:2222\nuser: ubuntu\nsshKey: \"\"\npassword: \"\"\n"
	if got != want {
		t.Fatalf("unexpected YAML:\n%s\nwant:\n%s", got, want)
	}
}

func TestSchemaToServerListIntegrationConfiguration_SSHTargets(t *testing.T) {
	got, err := marshalServerList(t, map[string]interface{}{
		"name":  "group",
		"users": []interface{}{"alice@example.com"},
		"ssh_targets": []interface{}{
			map[string]interface{}{"id": "web-1", "name": "Web 1", "host": "10.0.0.1", "port": 2222, "username": "admin"},
			map[string]interface{}{"id": "web-2", "host": "10.0.0.2"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Hosts   string   `yaml:"hosts"`
		Targets string   `yaml:"targets"`
		Users   []string `yaml:"users"`
	}
	if err := yaml.UnmarshalStrict([]byte(got), &map[string]interface{}{}); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte(got), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Hosts != "" || strings.Contains(got, "hosts:") {
		t.Fatalf("hosts must be omitted when ssh_targets is set:\n%s", got)
	}
	if len(cfg.Users) != 1 || cfg.Users[0] != "alice@example.com" {
		t.Fatalf("users not emitted: %v", cfg.Users)
	}
	// The backend decodes targets with KnownFields(true) into
	// {id,name,host,user,username,port(string),sshKey,password,users,teams,denyAll}.
	var targets []struct {
		ID       string `yaml:"id"`
		Name     string `yaml:"name"`
		Host     string `yaml:"host"`
		Port     string `yaml:"port"`
		Username string `yaml:"username"`
	}
	if err := yaml.UnmarshalStrict([]byte(cfg.Targets), &targets); err != nil {
		t.Fatalf("targets YAML does not match backend shape: %v\n%s", err, cfg.Targets)
	}
	if len(targets) != 2 || targets[0].Port != "2222" || targets[0].Username != "admin" || targets[0].Name != "Web 1" {
		t.Fatalf("unexpected first target: %+v", targets)
	}
	if targets[1].Port != "" || strings.Contains(cfg.Targets, "port: \"0\"") {
		t.Fatalf("unset port must be omitted: %s", cfg.Targets)
	}
	if !strings.Contains(cfg.Targets, "port: \"2222\"") {
		t.Fatalf("port must be a YAML string: %s", cfg.Targets)
	}
}

func TestSchemaToServerListIntegrationConfiguration_HostsAndTargets(t *testing.T) {
	_, err := marshalServerList(t, map[string]interface{}{
		"hosts":       []interface{}{"10.0.0.1"},
		"ssh_targets": []interface{}{map[string]interface{}{"id": "a", "host": "10.0.0.2"}},
	})
	if err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("expected hosts+ssh_targets error, got %v", err)
	}
}

func TestSchemaToServerListIntegrationConfiguration_DuplicateTargetID(t *testing.T) {
	_, err := marshalServerList(t, map[string]interface{}{
		"ssh_targets": []interface{}{
			map[string]interface{}{"id": "a", "host": "10.0.0.1"},
			map[string]interface{}{"id": "a", "host": "10.0.0.2"},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate id error, got %v", err)
	}
}

func TestMergeServerListUIOwnedKeys_CarriesOverUnredacted(t *testing.T) {
	desired := []byte("version: \"1\"\nname: group\ntargets: |\n  - id: a\n    host: 10.0.0.1\nusers:\n- hcl@example.com\n")
	current := map[string]interface{}{
		"users":       []interface{}{"ui@example.com"},
		"teams":       []interface{}{"ops"},
		"ipManagers":  []interface{}{"m@example.com"},
		"hostAliases": "web: 10.0.0.1",
		"hosts":       "10.0.0.1",
	}
	out, err := MergeServerListUIOwnedKeys(desired, current, nil, map[string]bool{"users": true})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]interface{}
	if err := yaml.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if u := got["users"].([]interface{}); len(u) != 1 || u[0] != "hcl@example.com" {
		t.Fatalf("HCL-owned users must win: %v", got["users"])
	}
	if tm := got["teams"].([]interface{}); len(tm) != 1 || tm[0] != "ops" {
		t.Fatalf("teams not carried over: %v", got["teams"])
	}
	if got["ipManagers"] == nil || got["hostAliases"] != "web: 10.0.0.1" {
		t.Fatalf("UI keys not carried over: %v", got)
	}
	if _, ok := got["hosts"]; ok {
		t.Fatal("legacy hosts must not be carried over")
	}
	if !strings.HasPrefix(string(out), "version:") {
		t.Fatalf("desired key order should be preserved:\n%s", out)
	}
}

func TestMergeServerListUIOwnedKeys_RedactedFailsClosed(t *testing.T) {
	desired := []byte("version: \"1\"\nname: group\n")
	current := map[string]interface{}{"users": []interface{}{""}, "teams": []interface{}{""}}
	redacted := []string{"teams[0]", "users[0]"}

	_, err := MergeServerListUIOwnedKeys(desired, current, redacted, nil)
	if err == nil || !strings.Contains(err.Error(), "users, teams") || !strings.Contains(err.Error(), "upgrade Adaptive") {
		t.Fatalf("expected fail-closed error naming keys, got %v", err)
	}

	// Keys owned by HCL replace the stored value, so their redaction is harmless.
	if _, err := MergeServerListUIOwnedKeys(desired, current, redacted, map[string]bool{"users": true, "teams": true}); err != nil {
		t.Fatalf("HCL-owned redacted keys must not block: %v", err)
	}
}

func TestMergeServerListUIOwnedKeys_LegacyServerAccess(t *testing.T) {
	desired := []byte("version: \"1\"\nname: group\n")
	current := map[string]interface{}{
		"servers": []interface{}{map[string]interface{}{"host": "10.0.0.1", "denyAll": true}},
	}
	if _, err := MergeServerListUIOwnedKeys(desired, current, nil, nil); err == nil || !strings.Contains(err.Error(), "per-server access") {
		t.Fatalf("expected legacy per-server access error, got %v", err)
	}
	if _, err := MergeServerListUIOwnedKeys(desired, nil, []string{"servers[0].users[0]"}, nil); err == nil || !strings.Contains(err.Error(), "servers") {
		t.Fatalf("expected redacted servers error, got %v", err)
	}
	current = map[string]interface{}{"servers": []interface{}{map[string]interface{}{"host": "10.0.0.1"}}}
	if _, err := MergeServerListUIOwnedKeys(desired, current, nil, nil); err != nil {
		t.Fatalf("plain legacy servers must not block: %v", err)
	}
}

func TestMergeServerListUIOwnedKeys_PerTargetAccess(t *testing.T) {
	desired := []byte("version: \"1\"\nname: group\n")
	for _, target := range []map[string]interface{}{
		{"id": "web-1", "host": "10.0.0.1", "users": []interface{}{"u1"}},
		{"id": "web-1", "host": "10.0.0.1", "teams": []interface{}{"t1"}},
		{"id": "web-1", "host": "10.0.0.1", "denyAll": true},
	} {
		current := map[string]interface{}{"targets": []interface{}{target}}
		if _, err := MergeServerListUIOwnedKeys(desired, current, nil, nil); err == nil || !strings.Contains(err.Error(), "target has its own") {
			t.Fatalf("expected per-target access error for %v, got %v", target, err)
		}
	}
	current := map[string]interface{}{"targets": []interface{}{map[string]interface{}{"id": "web-1", "host": "10.0.0.1"}}}
	if _, err := MergeServerListUIOwnedKeys(desired, current, nil, nil); err != nil {
		t.Fatalf("plain targets must not block: %v", err)
	}
}

func TestMergeServerListUIOwnedKeys_RefusesToClearStoredCredentials(t *testing.T) {
	desired := []byte("version: \"1\"\nname: group\nuser: ec2-user\nsshKey: \"\"\npassword: \"\"\n")
	if _, err := MergeServerListUIOwnedKeys(desired, nil, []string{"sshKey"}, nil); err == nil || !strings.Contains(err.Error(), "sshKey") {
		t.Fatalf("expected refusal to clear stored sshKey, got %v", err)
	}
	withKey := []byte("version: \"1\"\nname: group\nsshKey: abc\npassword: \"\"\n")
	if _, err := MergeServerListUIOwnedKeys(withKey, nil, []string{"sshKey"}, nil); err != nil {
		t.Fatalf("HCL-set key must be allowed: %v", err)
	}
	if _, err := MergeServerListUIOwnedKeys(desired, nil, nil, nil); err != nil {
		t.Fatalf("no stored credentials must be allowed: %v", err)
	}
}

// The Terraform read API returns targets as the stored YAML string.
func TestMergeServerListUIOwnedKeys_PerTargetAccessFromYAMLString(t *testing.T) {
	desired := []byte("version: \"1\"\nname: group\n")
	current := map[string]interface{}{"targets": "- id: web-1\n  host: 10.0.0.1\n  users:\n    - u1\n"}
	if _, err := MergeServerListUIOwnedKeys(desired, current, nil, nil); err == nil || !strings.Contains(err.Error(), "target has its own") {
		t.Fatalf("expected per-target access error, got %v", err)
	}
	current = map[string]interface{}{"targets": "- id: web-1\n  host: 10.0.0.1\n  port: \"2222\"\n"}
	if _, err := MergeServerListUIOwnedKeys(desired, current, nil, nil); err != nil {
		t.Fatalf("plain targets must not block: %v", err)
	}
}

func TestCheckServerListUnmanagedServers(t *testing.T) {
	desired := []byte("version: \"1\"\ntargets: |\n  - id: web-1\n    host: 10.0.0.1\n    port: \"2222\"\n")
	stored := "- id: web-1\n  host: 10.0.0.1\n  port: \"2222\"\n"
	withExtra := stored + "- host: 10.9.9.9\n  port: \"22\"\n"

	if err := CheckServerListUnmanagedServers(desired, map[string]interface{}{"targets": stored}, nil); err != nil {
		t.Fatalf("matching servers must not block: %v", err)
	}
	err := CheckServerListUnmanagedServers(desired, map[string]interface{}{"targets": withExtra}, nil)
	if err == nil || !strings.Contains(err.Error(), "10.9.9.9:22") {
		t.Fatalf("expected unmanaged server error, got %v", err)
	}
	// A server Terraform applied before and HCL dropped is an intended removal.
	if err := CheckServerListUnmanagedServers(desired, map[string]interface{}{"targets": withExtra}, []string{"10.9.9.9:22"}); err != nil {
		t.Fatalf("removing a previously applied server must be allowed: %v", err)
	}
	// Converting legacy hosts to targets: user@host:port and bare hosts match.
	legacy := map[string]interface{}{"hosts": "ubuntu@10.0.0.1:2222\n"}
	if err := CheckServerListUnmanagedServers(desired, legacy, nil); err != nil {
		t.Fatalf("converted host must match its target: %v", err)
	}
	legacy = map[string]interface{}{"hosts": "10.0.0.1:2222, Web.Example.com"}
	if err := CheckServerListUnmanagedServers(desired, legacy, nil); err == nil || !strings.Contains(err.Error(), "web.example.com:22") {
		t.Fatalf("expected unmanaged legacy host error, got %v", err)
	}
}

func TestServerListAddressesFromSchemaValues(t *testing.T) {
	got := ServerListAddressesFromSchemaValues(
		[]interface{}{"ec2-user@10.0.0.5"},
		[]interface{}{map[string]interface{}{"id": "a", "host": "10.0.0.6", "port": 0}, map[string]interface{}{"id": "b", "host": "10.0.0.7", "port": 2200}},
	)
	want := "10.0.0.5:22,10.0.0.6:22,10.0.0.7:2200"
	if strings.Join(got, ",") != want {
		t.Fatalf("got %v, want %s", got, want)
	}
}
