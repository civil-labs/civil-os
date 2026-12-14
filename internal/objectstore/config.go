package objectstore

import (
	"fmt"
	"strings"

	"github.com/civil-labs/civil-os/internal/envconfig"
)

// SettingName is the bucket URL setting for a purpose in a service:
// CIVIL_OS_<SERVICE>_<MODULE>_<PURPOSE>_BUCKET_URL, upper case, with - as _.
// service is the envconfig service segment, e.g. envconfig.Writer.
func SettingName(service string, p Purpose) string {
	return envconfig.Key(service, p.settingSuffix()+"_BUCKET_URL")
}

// bucketURLs reads the bucket URL of every purpose for a service. It returns
// one error naming every missing setting, so a misconfigured service names
// them all at once.
func bucketURLs(env envconfig.Env, service string, purposes []Purpose) (map[string]string, error) {
	urls := make(map[string]string, len(purposes))
	var missing []string
	for _, p := range purposes {
		name := SettingName(service, p)
		v := env.Get(name)
		if v == "" {
			missing = append(missing, name)
			continue
		}
		urls[p.String()] = v
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required bucket URL settings: %s", strings.Join(missing, ", "))
	}
	return urls, nil
}
