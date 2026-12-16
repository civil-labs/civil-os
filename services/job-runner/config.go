package main

import (
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/civil-labs/civil-os/internal/envconfig"
	"github.com/civil-labs/civil-os/internal/jobs"
)

const service = envconfig.JobRunner

// Config holds job-runner's runtime configuration. See the configuration
// table in docs/architecture.md for the CIVIL_OS_JOB_RUNNER_* variables.
type Config struct {
	LogLevel         slog.Level
	Port             uint16
	DatabaseHost     string
	DatabasePort     uint16
	DatabaseUsername string
	DatabasePassword string
	DatabaseName     string

	ShutdownGrace     time.Duration
	Retention         time.Duration
	RetentionInterval time.Duration
}

// LoadConfig reads job-runner's configuration from env. It fails on any
// legacy CIVIL_* variable, a missing required variable, or an invalid
// value, naming the variable. Worker counts are read by LoadWorkers.
func LoadConfig(env envconfig.Env) (*Config, error) {
	if err := env.RejectLegacy(); err != nil {
		return nil, err
	}

	key := func(setting string) string { return envconfig.Key(service, setting) }

	if err := env.Require(key("DB_HOST"), key("DB_USER"), key("DB_PASS"), key("DB_NAME")); err != nil {
		return nil, err
	}

	level, levelErr := env.LogLevel(service)
	port, portErr := env.Port(key("PORT"), 50053)
	dbPort, dbPortErr := env.Port(key("DB_PORT"), 5432)
	grace, graceErr := env.Duration(key("SHUTDOWN_GRACE"), 30*time.Second)
	retention, retentionErr := env.Duration(key("OPERATION_RETENTION"), 720*time.Hour)
	interval, intervalErr := env.Duration(key("OPERATION_RETENTION_INTERVAL"), time.Hour)
	if err := errors.Join(levelErr, portErr, dbPortErr, graceErr, retentionErr, intervalErr); err != nil {
		return nil, err
	}

	return &Config{
		LogLevel:          level,
		Port:              port,
		DatabaseHost:      env.Get(key("DB_HOST")),
		DatabasePort:      dbPort,
		DatabaseUsername:  env.Get(key("DB_USER")),
		DatabasePassword:  env.Get(key("DB_PASS")),
		DatabaseName:      env.Get(key("DB_NAME")),
		ShutdownGrace:     grace,
		Retention:         retention,
		RetentionInterval: interval,
	}, nil
}

// LoadWorkers reads each module's worker count from
// CIVIL_OS_JOB_RUNNER_<MODULE>_WORKERS, jobs.DefaultWorkers when unset.
func LoadWorkers(env envconfig.Env, modules []string) (map[string]int, error) {
	workers := map[string]int{}
	var errs []error
	for _, m := range modules {
		n, err := env.Count(envconfig.Key(service, strings.ToUpper(m)+"_WORKERS"), jobs.DefaultWorkers)
		errs = append(errs, err)
		workers[m] = n
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return workers, nil
}
