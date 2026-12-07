// Package syncer writes the registry pull secret into every selected namespace
// and keeps it fresh.
package syncer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"

	"github.com/gopaytech/acr-pull-secret-sync/internal/acr"
	"github.com/gopaytech/acr-pull-secret-sync/internal/config"
	"github.com/gopaytech/acr-pull-secret-sync/internal/dockerconfig"
)

const (
	// ManagedByLabel marks secrets owned by this tool.
	ManagedByLabel = "app.kubernetes.io/managed-by"
	// ManagedByValue is the value of ManagedByLabel.
	ManagedByValue = "acr-pull-secret-sync"
	// ExpiryAnnotation records when the token in the secret expires.
	ExpiryAnnotation = "acr-pull-secret-sync/token-expiry"

	// retryInterval is the wait after a failed sync before the next try.
	retryInterval = time.Minute
)

// ErrNotSynced is returned when a namespace is handled before the first token was fetched.
var ErrNotSynced = errors.New("no token fetched yet")

// Syncer keeps the pull secret in every selected namespace up to date.
type Syncer struct {
	client kubernetes.Interface
	cfg    *config.Config
	tokens acr.TokenSource
	log    *slog.Logger

	mu      sync.RWMutex
	payload []byte
	expiry  time.Time

	ready atomic.Bool
}

// New returns a Syncer.
func New(client kubernetes.Interface, cfg *config.Config, tokens acr.TokenSource, log *slog.Logger) *Syncer {
	return &Syncer{client: client, cfg: cfg, tokens: tokens, log: log}
}

// Ready reports whether at least one full sync has succeeded.
func (s *Syncer) Ready() bool { return s.ready.Load() }

// SyncAll fetches a new token and writes it to every selected namespace.
// It returns an error if the token fetch fails or any namespace fails.
func (s *Syncer) SyncAll(ctx context.Context) error {
	tok, err := s.tokens.Token(ctx)
	if err != nil {
		return err
	}
	payload, err := dockerconfig.Build(s.cfg.Registries, tok.Username, tok.Password)
	if err != nil {
		return fmt.Errorf("build dockerconfigjson: %w", err)
	}
	s.mu.Lock()
	s.payload, s.expiry = payload, tok.Expiry
	s.mu.Unlock()

	nsList, err := s.client.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list namespaces: %w", err)
	}

	var errs []error
	written := 0
	for i := range nsList.Items {
		ns := &nsList.Items[i]
		if !s.wants(ns) {
			continue
		}
		if err := s.EnsureNamespace(ctx, ns.Name); err != nil {
			errs = append(errs, err)
			continue
		}
		written++
	}
	s.log.Info("sync finished", "namespaces", written, "failed", len(errs), "tokenExpiry", tok.Expiry)
	// Ready means the token and the API work. One bad namespace is logged and
	// retried, but it must not keep the whole Deployment unready.
	s.ready.Store(true)
	return errors.Join(errs...)
}

// EnsureNamespace writes the current token into one namespace.
func (s *Syncer) EnsureNamespace(ctx context.Context, namespace string) error {
	s.mu.RLock()
	payload, expiry := s.payload, s.expiry
	s.mu.RUnlock()
	if payload == nil {
		return ErrNotSynced
	}

	secrets := s.client.CoreV1().Secrets(namespace)
	existing, err := secrets.Get(ctx, s.cfg.SecretName, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		_, err = secrets.Create(ctx, s.desired(namespace, payload, expiry), metav1.CreateOptions{})
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create secret %s/%s: %w", namespace, s.cfg.SecretName, err)
		}
		s.log.Debug("secret created", "namespace", namespace)
		return nil
	case err != nil:
		return fmt.Errorf("get secret %s/%s: %w", namespace, s.cfg.SecretName, err)
	}

	if existing.Labels[ManagedByLabel] != ManagedByValue && !s.cfg.AdoptExisting {
		s.log.Warn("secret exists and is not managed by this tool, skipping (set ADOPT_EXISTING_SECRETS=true to take it over)",
			"namespace", namespace, "secret", s.cfg.SecretName)
		return nil
	}
	if existing.Type != corev1.SecretTypeDockerConfigJson {
		// The type field is immutable, so replace the secret.
		if err := secrets.Delete(ctx, existing.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("replace secret %s/%s: %w", namespace, s.cfg.SecretName, err)
		}
		_, err = secrets.Create(ctx, s.desired(namespace, payload, expiry), metav1.CreateOptions{})
		if err != nil {
			return fmt.Errorf("recreate secret %s/%s: %w", namespace, s.cfg.SecretName, err)
		}
		return nil
	}
	if bytes.Equal(existing.Data[corev1.DockerConfigJsonKey], payload) && existing.Labels[ManagedByLabel] == ManagedByValue {
		return nil
	}

	updated := existing.DeepCopy()
	if updated.Labels == nil {
		updated.Labels = map[string]string{}
	}
	updated.Labels[ManagedByLabel] = ManagedByValue
	if updated.Annotations == nil {
		updated.Annotations = map[string]string{}
	}
	setExpiry(updated.Annotations, expiry)
	updated.Data = map[string][]byte{corev1.DockerConfigJsonKey: payload}
	if _, err := secrets.Update(ctx, updated, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("update secret %s/%s: %w", namespace, s.cfg.SecretName, err)
	}
	s.log.Debug("secret updated", "namespace", namespace)
	return nil
}

// Run syncs on start, then every RefreshInterval, and fills new namespaces as
// soon as they appear. It returns when ctx is cancelled.
func (s *Syncer) Run(ctx context.Context) error {
	s.syncWithRetry(ctx)

	factory := informers.NewSharedInformerFactory(s.client, 0)
	nsInformer := factory.Core().V1().Namespaces().Informer()
	_, err := nsInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			ns, ok := obj.(*corev1.Namespace)
			if !ok || !s.wants(ns) {
				return
			}
			if err := s.EnsureNamespace(ctx, ns.Name); err != nil && !errors.Is(err, ErrNotSynced) {
				s.log.Error("write secret to new namespace", "namespace", ns.Name, "error", err)
			}
		},
	})
	if err != nil {
		return fmt.Errorf("add namespace handler: %w", err)
	}
	factory.Start(ctx.Done())
	defer factory.Shutdown()

	ticker := time.NewTicker(s.cfg.RefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			s.syncWithRetry(ctx)
		}
	}
}

// syncWithRetry runs SyncAll and retries every retryInterval until it succeeds,
// the next refresh is due, or ctx is cancelled.
func (s *Syncer) syncWithRetry(ctx context.Context) {
	deadline := time.Now().Add(s.cfg.RefreshInterval - retryInterval)
	for {
		err := s.SyncAll(ctx)
		if err == nil {
			return
		}
		s.log.Error("sync failed", "error", err)
		if time.Now().Add(retryInterval).After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retryInterval):
		}
	}
}

func (s *Syncer) wants(ns *corev1.Namespace) bool {
	if ns.Status.Phase == corev1.NamespaceTerminating || ns.DeletionTimestamp != nil {
		return false
	}
	return s.cfg.Selects(ns.Name)
}

func (s *Syncer) desired(namespace string, payload []byte, expiry time.Time) *corev1.Secret {
	annotations := map[string]string{}
	setExpiry(annotations, expiry)
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        s.cfg.SecretName,
			Namespace:   namespace,
			Labels:      map[string]string{ManagedByLabel: ManagedByValue},
			Annotations: annotations,
		},
		Type: corev1.SecretTypeDockerConfigJson,
		Data: map[string][]byte{corev1.DockerConfigJsonKey: payload},
	}
}

func setExpiry(annotations map[string]string, expiry time.Time) {
	if expiry.IsZero() {
		delete(annotations, ExpiryAnnotation)
		return
	}
	annotations[ExpiryAnnotation] = expiry.UTC().Format(time.RFC3339)
}
