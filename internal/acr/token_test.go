package acr

import (
	"testing"
	"time"

	cr "github.com/alibabacloud-go/cr-20181201/v2/client"
)

func ptr[T any](v T) *T { return &v }

func TestParse(t *testing.T) {
	exp := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	tok, err := parse(&cr.GetAuthorizationTokenResponseBody{
		IsSuccess:          ptr(true),
		TempUsername:       ptr("cr_temp_user"),
		AuthorizationToken: ptr("token"),
		ExpireTime:         ptr(exp.UnixMilli()),
	})
	if err != nil {
		t.Fatal(err)
	}
	if tok.Username != "cr_temp_user" || tok.Password != "token" || !tok.Expiry.Equal(exp) {
		t.Errorf("token = %+v", tok)
	}
}

func TestParseFailure(t *testing.T) {
	if _, err := parse(&cr.GetAuthorizationTokenResponseBody{IsSuccess: ptr(false), Code: ptr("INSTANCE_NOT_EXIST")}); err == nil {
		t.Error("want error when IsSuccess is false")
	}
	if _, err := parse(&cr.GetAuthorizationTokenResponseBody{IsSuccess: ptr(true)}); err == nil {
		t.Error("want error when username and token are empty")
	}
}
