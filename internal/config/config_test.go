package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func base() map[string]string {
	return map[string]string{
		"ACR_REGION":      "ap-southeast-5",
		"ACR_INSTANCE_ID": "cri-xxxxxxxx",
		"ACR_REGISTRIES":  "example-registry.ap-southeast-5.cr.aliyuncs.com, example-registry-vpc.ap-southeast-5.cr.aliyuncs.com",
	}
}

func TestLoadDefaults(t *testing.T) {
	c, err := load(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	if c.Endpoint != "cr.ap-southeast-5.aliyuncs.com" {
		t.Errorf("endpoint = %q", c.Endpoint)
	}
	if len(c.Registries) != 2 || c.Registries[1] != "example-registry-vpc.ap-southeast-5.cr.aliyuncs.com" {
		t.Errorf("registries = %v", c.Registries)
	}
	if c.SecretName != "acr-pull-secret" || c.RefreshInterval != 30*time.Minute || c.ListenAddr != ":8080" {
		t.Errorf("unexpected defaults: %+v", c)
	}
	if c.RunOnce || c.AdoptExisting {
		t.Errorf("bool defaults should be false")
	}
}

func TestLoadMissingRequired(t *testing.T) {
	_, err := load(env(map[string]string{}))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"ACR_REGION", "ACR_INSTANCE_ID", "ACR_REGISTRIES"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
}

func TestLoadRefreshInterval(t *testing.T) {
	for _, tc := range []struct {
		v  string
		ok bool
	}{{"30m", true}, {"59m", true}, {"1h", false}, {"2h", false}, {"30s", false}, {"abc", false}} {
		m := base()
		m["REFRESH_INTERVAL"] = tc.v
		_, err := load(env(m))
		if (err == nil) != tc.ok {
			t.Errorf("REFRESH_INTERVAL=%s: err=%v, want ok=%v", tc.v, err, tc.ok)
		}
	}
}

func TestLoadBadValues(t *testing.T) {
	for k, v := range map[string]string{
		"NAMESPACE_INCLUDE":      "(",
		"NAMESPACE_EXCLUDE":      "[",
		"RUN_ONCE":               "maybe",
		"ADOPT_EXISTING_SECRETS": "yes please",
	} {
		m := base()
		m[k] = v
		if _, err := load(env(m)); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%q: want error naming the key, got %v", k, v, err)
		}
	}
}

func TestSelects(t *testing.T) {
	m := base()
	m["NAMESPACE_INCLUDE"] = "^(team-|apps$)"
	m["NAMESPACE_EXCLUDE"] = "-sandbox$"
	c, err := load(env(m))
	if err != nil {
		t.Fatal(err)
	}
	for ns, want := range map[string]bool{
		"team-a":         true,
		"apps":           true,
		"team-a-sandbox": false,
		"kube-system":    false,
		"my-apps":        false,
	} {
		if got := c.Selects(ns); got != want {
			t.Errorf("Selects(%q) = %v, want %v", ns, got, want)
		}
	}
}
