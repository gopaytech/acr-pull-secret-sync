// Package acr fetches temporary login credentials for an Alibaba Cloud
// Container Registry Enterprise Edition instance.
package acr

import (
	"context"
	"errors"
	"fmt"
	"time"

	cr "github.com/alibabacloud-go/cr-20181201/v2/client"
	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	"github.com/aliyun/credentials-go/credentials"
)

// Token is a temporary registry login.
type Token struct {
	Username string
	Password string
	Expiry   time.Time
}

// TokenSource returns a fresh registry token.
type TokenSource interface {
	Token(ctx context.Context) (Token, error)
}

// Client calls GetAuthorizationToken on one instance.
type Client struct {
	instanceID string
	api        *cr.Client
}

// NewClient builds a Container Registry API client. Credentials come from the
// Alibaba Cloud default chain: ALIBABA_CLOUD_ACCESS_KEY_ID/SECRET, RRSA (OIDC),
// a credentials file, or the ECS instance RAM role.
func NewClient(region, endpoint, instanceID string) (*Client, error) {
	cred, err := credentials.NewCredential(nil)
	if err != nil {
		return nil, fmt.Errorf("load Alibaba Cloud credentials: %w", err)
	}
	api, err := cr.NewClient(&openapi.Config{
		RegionId:   &region,
		Endpoint:   &endpoint,
		Credential: cred,
	})
	if err != nil {
		return nil, fmt.Errorf("create Container Registry client: %w", err)
	}
	return &Client{instanceID: instanceID, api: api}, nil
}

// Token implements TokenSource.
func (c *Client) Token(_ context.Context) (Token, error) {
	resp, err := c.api.GetAuthorizationToken(&cr.GetAuthorizationTokenRequest{InstanceId: &c.instanceID})
	if err != nil {
		return Token{}, fmt.Errorf("GetAuthorizationToken: %w", err)
	}
	if resp == nil || resp.Body == nil {
		return Token{}, errors.New("GetAuthorizationToken: empty response")
	}
	return parse(resp.Body)
}

func parse(b *cr.GetAuthorizationTokenResponseBody) (Token, error) {
	if b.IsSuccess != nil && !*b.IsSuccess {
		return Token{}, fmt.Errorf("GetAuthorizationToken failed: code=%s", deref(b.Code))
	}
	t := Token{Username: deref(b.TempUsername), Password: deref(b.AuthorizationToken)}
	if t.Username == "" || t.Password == "" {
		return Token{}, errors.New("GetAuthorizationToken: response has no username or token")
	}
	if b.ExpireTime != nil {
		t.Expiry = time.UnixMilli(*b.ExpireTime)
	}
	return t, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
