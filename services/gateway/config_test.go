package main

import (
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/civil-labs/civil-os/internal/envconfig"
	"github.com/civil-labs/civil-os/internal/testutil"
)

func TestLoadConfigSharedEnv(t *testing.T) {
	cfg, err := LoadConfig(envconfig.FromMap(testutil.SharedEnv()))
	if err != nil {
		t.Fatal(err)
	}
	want := &Config{
		LogLevel:            slog.LevelDebug,
		Port:                8081,
		AuthServer:          "http://idp:5556",
		IDPHost:             "idp:5556",
		DBReaderHost:        "database-reader:50051",
		DBWriterHost:        "database-writer:50052",
		JobRunnerHost:       "job-runner:50053",
		TileServerHost:      "tile-server:3000",
		Audience:            "civil-os",
		AllowedClientsIds:   []string{"civil-os-dev", "cli"},
		InstanceMetadataUrl: "file:///etc/civil-os/instance-metadata.json",
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("LoadConfig = %+v\nwant %+v", cfg, want)
	}
}

func TestLoadConfigOptionalAndDefaults(t *testing.T) {
	env := testutil.WithEnv(testutil.SharedEnv(), map[string]string{
		"CIVIL_OS_GATEWAY_PORT":            "-",
		"CIVIL_OS_GATEWAY_LOG_LEVEL":       "-",
		"CIVIL_OS_GATEWAY_WRITER_HOST":     "-",
		"CIVIL_OS_GATEWAY_JOB_RUNNER_HOST": "-",
	})
	cfg, err := LoadConfig(envconfig.FromMap(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 8080 || cfg.LogLevel != slog.LevelWarn || cfg.DBWriterHost != "" || cfg.JobRunnerHost != "" || cfg.PolicyDir != "" {
		t.Errorf("got port %d, level %v, writer %q, job-runner %q, policy dir %q; want 8080, WARN (shared), empty, empty, empty",
			cfg.Port, cfg.LogLevel, cfg.DBWriterHost, cfg.JobRunnerHost, cfg.PolicyDir)
	}
}

// ALLOWED_CLIENT_IDS is optional: unset or [] accepts any client.
func TestLoadConfigAnyClient(t *testing.T) {
	for name, value := range map[string]string{"unset": "-", "empty array": "[]", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			env := testutil.WithEnv(testutil.SharedEnv(), map[string]string{"CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS": value})
			cfg, err := LoadConfig(envconfig.FromMap(env))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.AllowedClientsIds != nil {
				t.Errorf("AllowedClientsIds = %q, want nil (any client)", cfg.AllowedClientsIds)
			}
		})
	}
}

func TestLoadConfigRequireJWTAccessToken(t *testing.T) {
	for value, want := range map[string]bool{"-": false, "false": false, "true": true} {
		t.Run(value, func(t *testing.T) {
			env := testutil.WithEnv(testutil.SharedEnv(), map[string]string{"CIVIL_OS_GATEWAY_REQUIRE_JWT_ACCESS_TOKEN": value})
			cfg, err := LoadConfig(envconfig.FromMap(env))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.RequireJWTAccessToken != want {
				t.Errorf("RequireJWTAccessToken = %v, want %v", cfg.RequireJWTAccessToken, want)
			}
		})
	}
}

func TestLoadConfigPolicyDir(t *testing.T) {
	env := testutil.WithEnv(testutil.SharedEnv(), map[string]string{
		"CIVIL_OS_GATEWAY_POLICY_DIR": "/etc/civil-os/policy",
	})
	cfg, err := LoadConfig(envconfig.FromMap(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PolicyDir != "/etc/civil-os/policy" {
		t.Errorf("PolicyDir = %q, want /etc/civil-os/policy", cfg.PolicyDir)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	tests := []struct {
		name      string
		overrides map[string]string
		wantErr   string
	}{
		{"legacy variable", map[string]string{"CIVIL_AUTH_SERVER": "idp"}, "CIVIL_AUTH_SERVER"},
		{"missing auth server", map[string]string{"CIVIL_OS_GATEWAY_AUTH_SERVER": "-"}, "CIVIL_OS_GATEWAY_AUTH_SERVER"},
		{"missing reader", map[string]string{"CIVIL_OS_GATEWAY_READER_HOST": ""}, "CIVIL_OS_GATEWAY_READER_HOST"},
		{"missing metadata", map[string]string{"CIVIL_OS_GATEWAY_INSTANCE_METADATA_URL": "-"}, "CIVIL_OS_GATEWAY_INSTANCE_METADATA_URL"},
		{"client IDs not JSON", map[string]string{"CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS": "web,cli"}, "JSON array"},
		{"missing audience", map[string]string{"CIVIL_OS_GATEWAY_AUDIENCE": "-"}, "CIVIL_OS_GATEWAY_AUDIENCE"},
		{"empty audience", map[string]string{"CIVIL_OS_GATEWAY_AUDIENCE": ""}, "CIVIL_OS_GATEWAY_AUDIENCE"},
		{"require access token not a bool", map[string]string{"CIVIL_OS_GATEWAY_REQUIRE_JWT_ACCESS_TOKEN": "yes"}, "CIVIL_OS_GATEWAY_REQUIRE_JWT_ACCESS_TOKEN"},
		{"bad port", map[string]string{"CIVIL_OS_GATEWAY_PORT": "0"}, "CIVIL_OS_GATEWAY_PORT"},
		{"bad log level", map[string]string{"CIVIL_OS_GATEWAY_LOG_LEVEL": "trace"}, "CIVIL_OS_GATEWAY_LOG_LEVEL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadConfig(envconfig.FromMap(testutil.WithEnv(testutil.SharedEnv(), tt.overrides)))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}
