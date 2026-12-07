package dockerconfig

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestBuild(t *testing.T) {
	regs := []string{"a.example.com", "b.example.com"}
	raw, err := Build(regs, "cr_temp_user", "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	var got file
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Auths) != 2 {
		t.Fatalf("auths = %v", got.Auths)
	}
	wantAuth := base64.StdEncoding.EncodeToString([]byte("cr_temp_user:s3cret"))
	for _, r := range regs {
		e, ok := got.Auths[r]
		if !ok {
			t.Fatalf("missing registry %s", r)
		}
		if e.Username != "cr_temp_user" || e.Password != "s3cret" || e.Auth != wantAuth {
			t.Errorf("entry for %s = %+v", r, e)
		}
	}
}
