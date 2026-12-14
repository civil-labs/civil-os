package objectstore

import (
	"regexp"
	"strings"

	"connectrpc.com/connect"
	"github.com/google/uuid"
)

// Key layout (docs/archive/object-storage/spec.md#key-layout):
//
//	pending/<module>/<purpose>/<upload_id>                  not yet recorded
//	<module>/<purpose>/<feature path>/<upload_id>[.<ext>]   recorded
//
// pending/ comes first so one lifecycle rule per bucket expires every
// purpose's pending uploads. Every recorded key ends with its upload ID, so
// two uploads never share one.

const pendingPrefix = "pending/"

var (
	segmentRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	extRE     = regexp.MustCompile(`^[a-z0-9]+$`)
)

// pendingKey is where an upload lands before it is recorded.
func pendingKey(p Purpose, uploadID uuid.UUID) string {
	return pendingPrefix + p.Module + "/" + p.Name + "/" + uploadID.String()
}

// recordedPrefix is the prefix every recorded key of the purpose has.
func recordedPrefix(p Purpose) string {
	return p.Module + "/" + p.Name + "/"
}

// recordedKey is an upload's permanent key. featurePath is the feature's own
// path, built from public IDs (e.g. a roll's), and may be empty; ext is an
// optional extension without its dot.
func recordedKey(p Purpose, featurePath string, uploadID uuid.UUID, ext string) (string, error) {
	if err := checkFeaturePath(featurePath); err != nil {
		return "", err
	}
	if ext != "" && !extRE.MatchString(ext) {
		return "", newError(connect.CodeInternal, "extension %q must match [a-z0-9]+", ext)
	}
	var b strings.Builder
	b.WriteString(recordedPrefix(p))
	if featurePath != "" {
		b.WriteString(featurePath)
		b.WriteByte('/')
	}
	b.WriteString(uploadID.String())
	if ext != "" {
		b.WriteByte('.')
		b.WriteString(ext)
	}
	return b.String(), nil
}

// checkFeaturePath refuses a path that could leave the purpose's prefix or
// make an ambiguous key. A bad path is the feature's bug, so it's Internal.
func checkFeaturePath(path string) error {
	if path == "" {
		return nil
	}
	for seg := range strings.SplitSeq(path, "/") {
		switch {
		case seg == "":
			return newError(connect.CodeInternal, "feature path %q has an empty segment or a leading or trailing /", path)
		case seg == "." || seg == "..":
			return newError(connect.CodeInternal, "feature path %q has a %q segment", path, seg)
		case !segmentRE.MatchString(seg):
			return newError(connect.CodeInternal, "feature path %q has characters outside [A-Za-z0-9_.-]", path)
		}
	}
	return nil
}

// ownsKey reports whether key lies under one of the purpose's prefixes.
func ownsKey(p Purpose, key string) bool {
	return strings.HasPrefix(key, pendingPrefix+recordedPrefix(p)) || strings.HasPrefix(key, recordedPrefix(p))
}
