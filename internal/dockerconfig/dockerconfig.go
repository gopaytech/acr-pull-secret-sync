// Package dockerconfig renders a kubernetes.io/dockerconfigjson payload.
package dockerconfig

import (
	"encoding/base64"
	"encoding/json"
)

type entry struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Auth     string `json:"auth"`
}

type file struct {
	Auths map[string]entry `json:"auths"`
}

// Build returns the .dockerconfigjson content that logs in to every registry
// with the same username and password.
func Build(registries []string, username, password string) ([]byte, error) {
	auth := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	f := file{Auths: make(map[string]entry, len(registries))}
	for _, r := range registries {
		f.Auths[r] = entry{Username: username, Password: password, Auth: auth}
	}
	return json.Marshal(f)
}
