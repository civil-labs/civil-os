package testutil

// SharedEnv returns one environment holding every service's variables, as a
// compose file or ConfigMap shared by all services would. Each service's
// config tests load from it to prove they read only their own names.
func SharedEnv() map[string]string {
	return map[string]string{
		"CIVIL_OS_LOG_LEVEL": "WARN",

		"CIVIL_OS_GATEWAY_PORT":                  "8081",
		"CIVIL_OS_GATEWAY_LOG_LEVEL":             "DEBUG",
		"CIVIL_OS_GATEWAY_AUTH_SERVER":           "http://idp:5556",
		"CIVIL_OS_GATEWAY_IDP_HOST":              "idp:5556",
		"CIVIL_OS_GATEWAY_READER_HOST":           "database-reader:50051",
		"CIVIL_OS_GATEWAY_WRITER_HOST":           "database-writer:50052",
		"CIVIL_OS_GATEWAY_JOB_RUNNER_HOST":       "job-runner:50053",
		"CIVIL_OS_GATEWAY_TILE_SERVER_HOST":      "tile-server:3000",
		"CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS":    `["civil-os-dev","cli"]`,
		"CIVIL_OS_GATEWAY_AUDIENCE":              "civil-os",
		"CIVIL_OS_GATEWAY_INSTANCE_METADATA_URL": "file:///etc/civil-os/instance-metadata.json",

		"CIVIL_OS_READER_DB_HOST": "reader-db",
		"CIVIL_OS_READER_DB_PORT": "5433",
		"CIVIL_OS_READER_DB_USER": "reader",
		"CIVIL_OS_READER_DB_PASS": "reader-pass",
		"CIVIL_OS_READER_DB_NAME": "civil",

		"CIVIL_OS_READER_REAL_PROPERTY_ASSESSMENT_DATASETS_BUCKET_URL":      "s3://reader-datasets?region=us-east-1",
		"CIVIL_OS_READER_REAL_PROPERTY_ASSESSMENT_MODELING_RUNS_BUCKET_URL": "s3://reader-modeling-runs?region=us-east-1",

		"CIVIL_OS_WRITER_PORT":      "50062",
		"CIVIL_OS_WRITER_LOG_LEVEL": "error",
		"CIVIL_OS_WRITER_DB_HOST":   "writer-db",
		"CIVIL_OS_WRITER_DB_USER":   "writer",
		"CIVIL_OS_WRITER_DB_PASS":   "writer-pass",
		"CIVIL_OS_WRITER_DB_NAME":   "civil",

		"CIVIL_OS_TILE_SERVER_DATABASE_URL": "postgres://tiles@db/civil",

		"CIVIL_OS_JOB_RUNNER_PORT":                         "50063",
		"CIVIL_OS_JOB_RUNNER_DB_HOST":                      "job-runner-db",
		"CIVIL_OS_JOB_RUNNER_DB_USER":                      "job-runner",
		"CIVIL_OS_JOB_RUNNER_DB_PASS":                      "job-runner-pass",
		"CIVIL_OS_JOB_RUNNER_DB_NAME":                      "civil",
		"CIVIL_OS_JOB_RUNNER_CORE_WORKERS":                 "3",
		"CIVIL_OS_JOB_RUNNER_SHUTDOWN_GRACE":               "45s",
		"CIVIL_OS_JOB_RUNNER_OPERATION_RETENTION_INTERVAL": "5s",

		"CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_DATASETS_BUCKET_URL":      "s3://job-runner-datasets?region=us-east-1",
		"CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_MODELING_RUNS_BUCKET_URL": "s3://job-runner-modeling-runs?region=us-east-1",
	}
}

// WithEnv returns a copy of base with overrides applied; an override with
// value "-" deletes the key.
func WithEnv(base map[string]string, overrides map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(overrides))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overrides {
		if v == "-" {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}
