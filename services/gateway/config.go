package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/civil-labs/civil-os/internal/envconfig"
)

const service = envconfig.Gateway

// Config holds all the runtime configuration. See spec §5.5 / docs/architecture.md
// for the CIVIL_OS_GATEWAY_* variables.
type Config struct {
	LogLevel          slog.Level
	Port              uint16
	AuthServer        string
	IDPHost           string // Use local address here. Its where the gateway will make requests for JWKS
	DBReaderHost      string
	DBWriterHost      string // Optional. Empty disables writes: every write RPC returns Unavailable.
	JobRunnerHost     string // Optional. Empty disables starting and cancelling jobs: those RPCs return Unavailable.
	TileServerHost    string
	Audience          string   // civil-os's audience: a token's aud must contain it
	AllowedClientsIds []string // Optional. When set, a token's azp (or client_id) must be in it.
	// RequireJWTAccessToken refuses tokens whose JOSE typ isn't at+jwt (RFC 9068).
	RequireJWTAccessToken bool
	InstanceMetadataUrl   string
	PolicyDir             string // Optional. Empty uses the embedded default policy.
}

// LoadConfig reads the gateway's configuration from env. It fails on any
// legacy CIVIL_* variable, a missing required variable, or an invalid value.
func LoadConfig(env envconfig.Env) (*Config, error) {
	if err := env.RejectLegacy(); err != nil {
		return nil, err
	}

	key := func(setting string) string { return envconfig.Key(service, setting) }

	if err := env.Require(
		key("AUTH_SERVER"),
		key("IDP_HOST"),
		key("TILE_SERVER_HOST"),
		key("AUDIENCE"),
		key("READER_HOST"),
		key("INSTANCE_METADATA_URL"),
	); err != nil {
		return nil, err
	}

	level, levelErr := env.LogLevel(service)
	port, portErr := env.Port(key("PORT"), 8080)
	clientIDs, clientIDsErr := parseAllowedClientIDs(key("ALLOWED_CLIENT_IDS"), env.Get(key("ALLOWED_CLIENT_IDS")))
	requireAT, requireATErr := parseBool(key("REQUIRE_JWT_ACCESS_TOKEN"), env.Get(key("REQUIRE_JWT_ACCESS_TOKEN")))
	if err := errors.Join(levelErr, portErr, clientIDsErr, requireATErr); err != nil {
		return nil, err
	}

	return &Config{
		LogLevel:              level,
		Port:                  port,
		AuthServer:            env.Get(key("AUTH_SERVER")),
		IDPHost:               env.Get(key("IDP_HOST")),
		TileServerHost:        env.Get(key("TILE_SERVER_HOST")),
		DBReaderHost:          env.Get(key("READER_HOST")),
		DBWriterHost:          env.Get(key("WRITER_HOST")),
		JobRunnerHost:         env.Get(key("JOB_RUNNER_HOST")),
		Audience:              env.Get(key("AUDIENCE")),
		AllowedClientsIds:     clientIDs,
		RequireJWTAccessToken: requireAT,
		InstanceMetadataUrl:   env.Get(key("INSTANCE_METADATA_URL")),
		PolicyDir:             env.Get(key("POLICY_DIR")),
	}, nil
}

// parseAllowedClientIDs parses a JSON array of OAuth client IDs. Unset or an
// empty array means any client (nil). Anything that isn't a JSON array of
// strings is an error, so a typo can't silently open or close the gateway.
func parseAllowedClientIDs(name, value string) ([]string, error) {
	if value == "" {
		return nil, nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(value), &ids); err != nil {
		return nil, fmt.Errorf("invalid %s: want a JSON array of client IDs, e.g. [\"web\",\"cli\"]: %w", name, err)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return ids, nil
}

// parseBool reads "true" or "false". Unset is false; any other value is an
// error rather than a guess.
func parseBool(name, value string) (bool, error) {
	switch value {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, fmt.Errorf("invalid %s: want true or false, got %q", name, value)
}
