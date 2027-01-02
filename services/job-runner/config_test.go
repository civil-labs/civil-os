package main

import (
	"log/slog"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/civil-labs/civil-os/internal/envconfig"
	"github.com/civil-labs/civil-os/internal/testutil"
)

func TestLoadConfigSharedEnv(t *testing.T) {
	env := envconfig.FromMap(testutil.SharedEnv())
	cfg, err := LoadConfig(env)
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		LogLevel:          slog.LevelWarn,
		Port:              50063,
		DatabaseHost:      "job-runner-db",
		DatabasePort:      5432,
		DatabaseUsername:  "job-runner",
		DatabasePassword:  "job-runner-pass",
		DatabaseName:      "civil",
		ShutdownGrace:     45 * time.Second,
		Retention:         720 * time.Hour,
		RetentionInterval: 5 * time.Second,
	}
	if *cfg != want {
		t.Errorf("LoadConfig = %+v, want %+v", *cfg, want)
	}

	workers, err := LoadWorkers(env, []string{"core", "testmod"})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"core": 3, "testmod": 2}; !maps.Equal(workers, want) {
		t.Errorf("LoadWorkers = %v, want %v", workers, want)
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := LoadConfig(envconfig.FromMap(map[string]string{
		"CIVIL_OS_JOB_RUNNER_DB_HOST": "db", "CIVIL_OS_JOB_RUNNER_DB_USER": "u",
		"CIVIL_OS_JOB_RUNNER_DB_PASS": "p", "CIVIL_OS_JOB_RUNNER_DB_NAME": "civil",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 50053 || cfg.ShutdownGrace != 30*time.Second || cfg.Retention != 720*time.Hour ||
		cfg.RetentionInterval != time.Hour || cfg.LogLevel != slog.LevelInfo {
		t.Errorf("defaults: %+v", *cfg)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	tests := []struct {
		name      string
		overrides map[string]string
		wantErr   string
	}{
		{"legacy variable", map[string]string{"CIVIL_DB_HOST": "db"}, "CIVIL_DB_HOST"},
		{"missing host", map[string]string{"CIVIL_OS_JOB_RUNNER_DB_HOST": "-"}, "CIVIL_OS_JOB_RUNNER_DB_HOST"},
		{"empty password", map[string]string{"CIVIL_OS_JOB_RUNNER_DB_PASS": ""}, "CIVIL_OS_JOB_RUNNER_DB_PASS"},
		{"bad port", map[string]string{"CIVIL_OS_JOB_RUNNER_PORT": "http"}, "CIVIL_OS_JOB_RUNNER_PORT"},
		{"bad grace", map[string]string{"CIVIL_OS_JOB_RUNNER_SHUTDOWN_GRACE": "30"}, "CIVIL_OS_JOB_RUNNER_SHUTDOWN_GRACE"},
		{"zero retention", map[string]string{"CIVIL_OS_JOB_RUNNER_OPERATION_RETENTION": "0s"}, "CIVIL_OS_JOB_RUNNER_OPERATION_RETENTION"},
		{"negative interval", map[string]string{"CIVIL_OS_JOB_RUNNER_OPERATION_RETENTION_INTERVAL": "-1h"}, "CIVIL_OS_JOB_RUNNER_OPERATION_RETENTION_INTERVAL"},
		{"bad log level", map[string]string{"CIVIL_OS_JOB_RUNNER_LOG_LEVEL": "loud"}, "CIVIL_OS_JOB_RUNNER_LOG_LEVEL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadConfig(envconfig.FromMap(testutil.WithEnv(testutil.SharedEnv(), tt.overrides)))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want one naming %s", err, tt.wantErr)
			}
		})
	}

	for _, bad := range []string{"0", "many"} {
		env := envconfig.FromMap(testutil.WithEnv(testutil.SharedEnv(), map[string]string{"CIVIL_OS_JOB_RUNNER_CORE_WORKERS": bad}))
		if _, err := LoadWorkers(env, []string{"core"}); err == nil || !strings.Contains(err.Error(), "CIVIL_OS_JOB_RUNNER_CORE_WORKERS") {
			t.Errorf("workers %q: err = %v, want one naming CIVIL_OS_JOB_RUNNER_CORE_WORKERS", bad, err)
		}
	}
}

func TestRegistry(t *testing.T) {
	cfg, err := LoadConfig(envconfig.FromMap(testutil.SharedEnv()))
	if err != nil {
		t.Fatal(err)
	}
	r, err := newRegistry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	k, ok := r.Kind("core.operation_retention")
	if !ok || k.Interval != 5*time.Second || !k.Periodic() {
		t.Errorf("core.operation_retention: %+v, registered %v", k, ok)
	}
	k, ok = r.Kind(modelingDatasetKindName)
	if !ok || k.FullName() != "real_property_assessment.modeling_dataset" || k.Periodic() ||
		k.MaxAttempts != 3 || k.Timeout != 4*time.Hour {
		t.Errorf("%s: %+v, registered %v", modelingDatasetKindName, k, ok)
	}
	k, ok = r.Kind(modelingRunKindName)
	if !ok || k.FullName() != "real_property_assessment.modeling_run" || k.Periodic() ||
		k.MaxAttempts != 3 || k.Timeout != 2*time.Hour {
		t.Errorf("%s: %+v, registered %v", modelingRunKindName, k, ok)
	}
}

// job-runner refuses to start without the bucket of a purpose it uses.
func TestOpenStoreNamesTheMissingSetting(t *testing.T) {
	for _, name := range []string{
		"CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_DATASETS_BUCKET_URL",
		"CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_MODELING_RUNS_BUCKET_URL",
	} {
		env := envconfig.FromMap(testutil.WithEnv(testutil.SharedEnv(), map[string]string{name: "-"}))
		if _, err := openStore(t.Context(), env); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("err = %v, want one naming %s", err, name)
		}
	}
	store, err := openStore(t.Context(), envconfig.FromMap(testutil.SharedEnv()))
	if err != nil {
		t.Fatal(err)
	}
	store.Close()
}
