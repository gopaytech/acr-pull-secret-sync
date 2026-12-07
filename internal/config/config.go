// Package config loads the runtime configuration from environment variables.
package config

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config is the full runtime configuration.
type Config struct {
	// Region is the Alibaba Cloud region of the Container Registry instance, e.g. ap-southeast-5.
	Region string
	// InstanceID is the Container Registry Enterprise Edition instance ID (cri-...).
	InstanceID string
	// Endpoint is the Container Registry API endpoint. Defaults to cr.<region>.aliyuncs.com.
	Endpoint string
	// Registries are the registry hostnames written into the pull secret.
	Registries []string
	// SecretName is the name of the image pull secret created in each namespace.
	SecretName string
	// NamespaceInclude selects the namespaces that get the secret.
	NamespaceInclude *regexp.Regexp
	// NamespaceExclude removes namespaces from the include set. Optional.
	NamespaceExclude *regexp.Regexp
	// RefreshInterval is how often a new token is fetched and written.
	RefreshInterval time.Duration
	// ListenAddr serves /healthz and /readyz. Empty disables the server.
	ListenAddr string
	// RunOnce syncs one time and exits, for use in a CronJob.
	RunOnce bool
	// AdoptExisting lets the tool overwrite a secret with the same name that it
	// did not create. Useful when migrating from another tool.
	AdoptExisting bool
}

// tokenLifetime is the validity of a Container Registry temporary password.
const tokenLifetime = time.Hour

// Load reads the configuration from the environment.
func Load() (*Config, error) {
	return load(os.Getenv)
}

func load(getenv func(string) string) (*Config, error) {
	c := &Config{
		Region:     strings.TrimSpace(getenv("ACR_REGION")),
		InstanceID: strings.TrimSpace(getenv("ACR_INSTANCE_ID")),
		Endpoint:   strings.TrimSpace(getenv("ACR_ENDPOINT")),
		SecretName: valueOr(getenv("SECRET_NAME"), "acr-pull-secret"),
		ListenAddr: valueOr(getenv("LISTEN_ADDR"), ":8080"),
	}

	var errs []string
	if c.Region == "" {
		errs = append(errs, "ACR_REGION is required")
	}
	if c.InstanceID == "" {
		errs = append(errs, "ACR_INSTANCE_ID is required")
	}
	if c.Endpoint == "" && c.Region != "" {
		c.Endpoint = fmt.Sprintf("cr.%s.aliyuncs.com", c.Region)
	}

	for _, r := range strings.Split(getenv("ACR_REGISTRIES"), ",") {
		if r = strings.TrimSpace(r); r != "" {
			c.Registries = append(c.Registries, r)
		}
	}
	if len(c.Registries) == 0 {
		errs = append(errs, "ACR_REGISTRIES is required (comma-separated registry hostnames)")
	}

	include, err := regexp.Compile(valueOr(getenv("NAMESPACE_INCLUDE"), ".*"))
	if err != nil {
		errs = append(errs, fmt.Sprintf("NAMESPACE_INCLUDE: %v", err))
	}
	c.NamespaceInclude = include
	if v := getenv("NAMESPACE_EXCLUDE"); v != "" {
		exclude, err := regexp.Compile(v)
		if err != nil {
			errs = append(errs, fmt.Sprintf("NAMESPACE_EXCLUDE: %v", err))
		}
		c.NamespaceExclude = exclude
	}

	interval, err := time.ParseDuration(valueOr(getenv("REFRESH_INTERVAL"), "30m"))
	switch {
	case err != nil:
		errs = append(errs, fmt.Sprintf("REFRESH_INTERVAL: %v", err))
	case interval < time.Minute || interval >= tokenLifetime:
		errs = append(errs, fmt.Sprintf("REFRESH_INTERVAL must be at least 1m and below %s (the token lifetime), got %s", tokenLifetime, interval))
	}
	c.RefreshInterval = interval

	c.RunOnce = parseBool(getenv, "RUN_ONCE", &errs)
	c.AdoptExisting = parseBool(getenv, "ADOPT_EXISTING_SECRETS", &errs)

	if len(errs) > 0 {
		return nil, fmt.Errorf("invalid configuration: %s", strings.Join(errs, "; "))
	}
	return c, nil
}

// Selects reports whether the namespace should hold the pull secret.
func (c *Config) Selects(namespace string) bool {
	if !c.NamespaceInclude.MatchString(namespace) {
		return false
	}
	return c.NamespaceExclude == nil || !c.NamespaceExclude.MatchString(namespace)
}

func parseBool(getenv func(string) string, key string, errs *[]string) bool {
	v := strings.TrimSpace(getenv(key))
	if v == "" {
		return false
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		*errs = append(*errs, fmt.Sprintf("%s: %v", key, err))
	}
	return b
}

func valueOr(v, def string) string {
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return def
}
