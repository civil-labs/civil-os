package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/rego"
)

// defaultPolicy is civil-os's default authorization policy
// (services/gateway/policy). CIVIL_OS_GATEWAY_POLICY_DIR replaces it.
//
//go:embed policy/*.rego
var defaultPolicy embed.FS

// policyPackage is the package the gateway evaluates. Its allow (boolean) and
// rule (string) decide each request (docs/archive/opa-authorization/spec.md).
const policyPackage = "data.civil_os.authz"

// policyReloadDebounce is how long the watcher waits after the last change in
// the policy directory before reloading it. A ConfigMap update is a burst of
// events (a new directory, a symlink swap, a removal).
var policyReloadDebounce = time.Second

// loadedPolicy is a compiled policy and the revision that identifies it in
// logs.
type loadedPolicy struct {
	query    rego.PreparedEvalQuery
	revision string
}

// loadPolicy compiles every *.rego file in dir of fsys, except *_test.rego and
// hidden files (a ConfigMap volume's ..data and timestamped directories). It
// fails on an unreadable or empty directory, a parse or compile error, or a
// policy that never declares package civil_os.authz.
func loadPolicy(ctx context.Context, fsys fs.FS, dir, revisionPrefix string) (*loadedPolicy, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, ".") || !strings.HasSuffix(n, ".rego") || strings.HasSuffix(n, "_test.rego") {
			continue
		}
		names = append(names, n)
	}
	if len(names) == 0 {
		return nil, errors.New("no .rego files")
	}
	slices.Sort(names)

	h := sha256.New()
	opts := []func(*rego.Rego){rego.Query(policyPackage)}
	declaresPackage := false
	for _, n := range names {
		src, err := fs.ReadFile(fsys, path.Join(dir, n))
		if err != nil {
			return nil, err
		}
		module, err := ast.ParseModule(n, string(src))
		if err != nil {
			return nil, err
		}
		if module.Package.Path.String() == policyPackage {
			declaresPackage = true
		}
		h.Write([]byte(n))
		h.Write([]byte{0})
		h.Write(src)
		h.Write([]byte{0})
		opts = append(opts, rego.ParsedModule(module))
	}
	if !declaresPackage {
		return nil, fmt.Errorf("no file declares package %s", strings.TrimPrefix(policyPackage, "data."))
	}

	query, err := rego.New(opts...).PrepareForEval(ctx)
	if err != nil {
		return nil, err
	}
	return &loadedPolicy{query: query, revision: revisionPrefix + hex.EncodeToString(h.Sum(nil))[:12]}, nil
}

// Authorizer holds the current policy. Reloads swap it atomically; a request
// keeps the policy it started with.
type Authorizer struct {
	logger  *slog.Logger
	current atomic.Pointer[loadedPolicy]
}

// NewAuthorizer loads the embedded default policy, or, if dir is set, the
// policy in dir, and then watches dir for changes until ctx ends. A policy
// that fails to load is an error: the gateway doesn't start without one.
func NewAuthorizer(ctx context.Context, dir string, logger *slog.Logger) (*Authorizer, error) {
	a := &Authorizer{logger: logger}
	if dir == "" {
		p, err := loadPolicy(ctx, defaultPolicy, "policy", "embedded-")
		if err != nil {
			return nil, fmt.Errorf("embedded policy: %w", err)
		}
		a.current.Store(p)
		logger.Info("policy loaded", slog.String("authz.policy_source", "embedded"), slog.String("authz.policy_revision", p.revision))
		return a, nil
	}

	p, err := loadPolicy(ctx, os.DirFS(dir), ".", "")
	if err != nil {
		return nil, fmt.Errorf("policy in %s: %w", dir, err)
	}
	a.current.Store(p)
	logger.Info("policy loaded", slog.String("authz.policy_source", dir), slog.String("authz.policy_revision", p.revision))

	if err := a.watch(ctx, dir); err != nil {
		return nil, fmt.Errorf("watching policy in %s: %w", dir, err)
	}
	return a, nil
}

// Revision is the current policy's revision.
func (a *Authorizer) Revision() string { return a.current.Load().revision }

// watch reloads dir, debounced, whenever anything in it changes, until ctx
// ends. It watches the directory, not single files, because a ConfigMap volume
// updates by swapping a symlink.
func (a *Authorizer) watch(ctx context.Context, dir string) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	if err := w.Add(dir); err != nil {
		w.Close()
		return err
	}

	go func() {
		defer w.Close()
		reload := make(chan struct{}, 1)
		var timer *time.Timer
		defer func() {
			if timer != nil {
				timer.Stop()
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-w.Events:
				if !ok {
					return
				}
				if timer == nil {
					timer = time.AfterFunc(policyReloadDebounce, func() {
						select {
						case reload <- struct{}{}:
						default:
						}
					})
				} else {
					timer.Reset(policyReloadDebounce)
				}
			case err, ok := <-w.Errors:
				if !ok {
					return
				}
				a.logger.Error("policy watcher error", slog.String("authz.policy_source", dir), slog.Any("error", err))
			case <-reload:
				a.reload(ctx, dir)
			}
		}
	}()
	return nil
}

// reload loads dir again. A policy that fails to load is rejected, and the
// last good one stays in force.
func (a *Authorizer) reload(ctx context.Context, dir string) {
	old := a.current.Load()
	p, err := loadPolicy(ctx, os.DirFS(dir), ".", "")
	if err != nil {
		a.logger.Error("policy rejected",
			slog.String("authz.policy_source", dir),
			slog.String("authz.policy_revision", old.revision),
			slog.Any("error", err))
		return
	}
	if p.revision == old.revision {
		return
	}
	a.current.Store(p)
	a.logger.Info("policy loaded",
		slog.String("authz.policy_source", dir),
		slog.String("authz.previous_policy_revision", old.revision),
		slog.String("authz.policy_revision", p.revision))
}
