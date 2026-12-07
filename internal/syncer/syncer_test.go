package syncer

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/gopaytech/acr-pull-secret-sync/internal/acr"
	"github.com/gopaytech/acr-pull-secret-sync/internal/config"
	"github.com/gopaytech/acr-pull-secret-sync/internal/dockerconfig"
)

type fakeTokens struct {
	tok acr.Token
	err error
	n   int
}

func (f *fakeTokens) Token(context.Context) (acr.Token, error) {
	f.n++
	return f.tok, f.err
}

func ns(name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NamespaceStatus{Phase: corev1.NamespaceActive}}
}

func testConfig() *config.Config {
	return &config.Config{
		Registries:       []string{"registry.example.com"},
		SecretName:       "acr-pull-secret",
		NamespaceInclude: regexp.MustCompile(".*"),
		NamespaceExclude: regexp.MustCompile("^kube-"),
		RefreshInterval:  30 * time.Minute,
	}
}

func newSyncer(t *testing.T, cfg *config.Config, tokens acr.TokenSource, objs ...runtime.Object) (*Syncer, *fake.Clientset) {
	t.Helper()
	client := fake.NewClientset(objs...)
	return New(client, cfg, tokens, slog.New(slog.NewTextHandler(io.Discard, nil))), client
}

func getSecret(t *testing.T, client *fake.Clientset, namespace string) *corev1.Secret {
	t.Helper()
	s, err := client.CoreV1().Secrets(namespace).Get(context.Background(), "acr-pull-secret", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret in %s: %v", namespace, err)
	}
	return s
}

func TestSyncAllCreatesInSelectedNamespaces(t *testing.T) {
	terminating := ns("going-away")
	terminating.Status.Phase = corev1.NamespaceTerminating
	exp := time.Now().Add(time.Hour).Truncate(time.Second)
	tokens := &fakeTokens{tok: acr.Token{Username: "u", Password: "p", Expiry: exp}}
	s, client := newSyncer(t, testConfig(), tokens, ns("default"), ns("team-a"), ns("kube-system"), terminating)

	if err := s.SyncAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !s.Ready() {
		t.Error("want ready after a successful sync")
	}

	want, _ := dockerconfig.Build([]string{"registry.example.com"}, "u", "p")
	for _, n := range []string{"default", "team-a"} {
		sec := getSecret(t, client, n)
		if sec.Type != corev1.SecretTypeDockerConfigJson {
			t.Errorf("%s: type = %s", n, sec.Type)
		}
		if string(sec.Data[corev1.DockerConfigJsonKey]) != string(want) {
			t.Errorf("%s: payload = %s", n, sec.Data[corev1.DockerConfigJsonKey])
		}
		if sec.Labels[ManagedByLabel] != ManagedByValue {
			t.Errorf("%s: missing managed-by label", n)
		}
		if sec.Annotations[ExpiryAnnotation] != exp.UTC().Format(time.RFC3339) {
			t.Errorf("%s: expiry annotation = %q", n, sec.Annotations[ExpiryAnnotation])
		}
	}
	for _, n := range []string{"kube-system", "going-away"} {
		_, err := client.CoreV1().Secrets(n).Get(context.Background(), "acr-pull-secret", metav1.GetOptions{})
		if !apierrors.IsNotFound(err) {
			t.Errorf("%s: want no secret, got err=%v", n, err)
		}
	}
}

func TestSyncAllRefreshesManagedSecret(t *testing.T) {
	tokens := &fakeTokens{tok: acr.Token{Username: "u", Password: "old"}}
	s, client := newSyncer(t, testConfig(), tokens, ns("team-a"))
	if err := s.SyncAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	tokens.tok.Password = "new"
	if err := s.SyncAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	want, _ := dockerconfig.Build([]string{"registry.example.com"}, "u", "new")
	if got := getSecret(t, client, "team-a").Data[corev1.DockerConfigJsonKey]; string(got) != string(want) {
		t.Errorf("payload not refreshed: %s", got)
	}
}

func foreignSecret(namespace string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "acr-pull-secret", Namespace: namespace},
		Type:       corev1.SecretTypeDockerConfigJson,
		Data:       map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{}}`)},
	}
}

func TestForeignSecretIsLeftAlone(t *testing.T) {
	tokens := &fakeTokens{tok: acr.Token{Username: "u", Password: "p"}}
	s, client := newSyncer(t, testConfig(), tokens, ns("team-a"), foreignSecret("team-a"))
	if err := s.SyncAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := string(getSecret(t, client, "team-a").Data[corev1.DockerConfigJsonKey]); got != `{"auths":{}}` {
		t.Errorf("foreign secret was changed: %s", got)
	}
}

func TestForeignSecretIsAdopted(t *testing.T) {
	cfg := testConfig()
	cfg.AdoptExisting = true
	tokens := &fakeTokens{tok: acr.Token{Username: "u", Password: "p"}}
	s, client := newSyncer(t, cfg, tokens, ns("team-a"), foreignSecret("team-a"))
	if err := s.SyncAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	sec := getSecret(t, client, "team-a")
	if sec.Labels[ManagedByLabel] != ManagedByValue {
		t.Error("adopted secret has no managed-by label")
	}
	want, _ := dockerconfig.Build(cfg.Registries, "u", "p")
	if string(sec.Data[corev1.DockerConfigJsonKey]) != string(want) {
		t.Errorf("adopted secret not updated: %s", sec.Data[corev1.DockerConfigJsonKey])
	}
}

func TestAdoptReplacesWrongType(t *testing.T) {
	cfg := testConfig()
	cfg.AdoptExisting = true
	opaque := foreignSecret("team-a")
	opaque.Type = corev1.SecretTypeOpaque
	tokens := &fakeTokens{tok: acr.Token{Username: "u", Password: "p"}}
	s, client := newSyncer(t, cfg, tokens, ns("team-a"), opaque)
	if err := s.SyncAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sec := getSecret(t, client, "team-a"); sec.Type != corev1.SecretTypeDockerConfigJson {
		t.Errorf("type = %s", sec.Type)
	}
}

func TestTokenErrorIsReturned(t *testing.T) {
	tokens := &fakeTokens{err: errors.New("boom")}
	s, _ := newSyncer(t, testConfig(), tokens, ns("team-a"))
	if err := s.SyncAll(context.Background()); err == nil {
		t.Fatal("want error")
	}
	if s.Ready() {
		t.Error("should not be ready after a failed sync")
	}
}

func TestEnsureNamespaceBeforeSync(t *testing.T) {
	s, _ := newSyncer(t, testConfig(), &fakeTokens{}, ns("team-a"))
	if err := s.EnsureNamespace(context.Background(), "team-a"); !errors.Is(err, ErrNotSynced) {
		t.Errorf("err = %v, want ErrNotSynced", err)
	}
}

func TestRunFillsNewNamespace(t *testing.T) {
	tokens := &fakeTokens{tok: acr.Token{Username: "u", Password: "p"}}
	s, client := newSyncer(t, testConfig(), tokens, ns("team-a"))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	waitFor(t, func() bool { return s.Ready() })
	if _, err := client.CoreV1().Namespaces().Create(context.Background(), ns("team-b"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		_, err := client.CoreV1().Secrets("team-b").Get(context.Background(), "acr-pull-secret", metav1.GetOptions{})
		return err == nil
	})
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}
