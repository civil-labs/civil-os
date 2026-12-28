package objectstore

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// MaxUploadSize is the largest single PUT: the smaller of S3's single-PUT
// limit (5 GiB) and Azure's single Put Blob limit (5000 MiB).
const MaxUploadSize int64 = 5000 << 20

// DefaultURLLifetime is how long upload and download URLs stay valid.
const DefaultURLLifetime = 15 * time.Minute

// reservedNames can't be module names (and so can't start a key), because
// the key layout uses them or may later.
var reservedNames = []string{"pending", "tmp", "system"}

var (
	// Module names may have underscores, as the schemas and job kinds they
	// share a name with do.
	moduleRE     = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	nameRE       = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	identifierRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
)

// Purpose is one kind of object a module stores, with one policy: say, the
// assessment module's certified roll uploads. The module that owns it
// declares it in Go and registers it at startup.
type Purpose struct {
	// Module is lower-case [a-z][a-z0-9_-]* and Name [a-z][a-z0-9-]*, unique
	// together.
	Module string
	Name   string

	// MaxSize is the largest upload accepted, in bytes, at most
	// MaxUploadSize.
	MaxSize int64
	// ContentTypes are the media types an upload may declare, lower case.
	ContentTypes []string
	// Checksums are the algorithms an upload may use, most preferred first.
	Checksums []Algorithm

	// CatalogTable is the purpose's catalog table as schema.table, and
	// CatalogID its bigint identity column (e.g. assessment.roll_uploads
	// and roll_upload_id). See docs/archive/object-storage/spec.md#catalog-rows.
	CatalogTable string
	CatalogID    string

	// BucketNeeds lists bucket-wide settings the purpose needs (versioning,
	// object lock). Documentation only: services don't probe buckets.
	BucketNeeds []string

	// URLLifetime shortens signed URLs below DefaultURLLifetime. Zero
	// means the default.
	URLLifetime time.Duration
}

// String returns module/name.
func (p Purpose) String() string { return p.Module + "/" + p.Name }

// urlLifetime returns the lifetime of the purpose's signed URLs.
func (p Purpose) urlLifetime() time.Duration {
	if p.URLLifetime > 0 {
		return p.URLLifetime
	}
	return DefaultURLLifetime
}

// settingSuffix is the <MODULE>_<PURPOSE> part of its bucket URL setting.
func (p Purpose) settingSuffix() string {
	return strings.ToUpper(strings.ReplaceAll(p.Module+"_"+p.Name, "-", "_"))
}

// validate checks the purpose on its own, without the registry.
func (p Purpose) validate() error {
	var errs []string
	if !moduleRE.MatchString(p.Module) {
		errs = append(errs, fmt.Sprintf("module name %q must match [a-z][a-z0-9_-]*", p.Module))
	}
	if !nameRE.MatchString(p.Name) {
		errs = append(errs, fmt.Sprintf("purpose name %q must match [a-z][a-z0-9-]*", p.Name))
	}
	if slices.Contains(reservedNames, p.Module) {
		errs = append(errs, fmt.Sprintf("module name %q is reserved", p.Module))
	}
	if slices.Contains(reservedNames, p.Name) {
		errs = append(errs, fmt.Sprintf("purpose name %q is reserved", p.Name))
	}
	if p.MaxSize <= 0 || p.MaxSize > MaxUploadSize {
		errs = append(errs, fmt.Sprintf("maximum size %d must be from 1 to %d bytes", p.MaxSize, MaxUploadSize))
	}
	if len(p.ContentTypes) == 0 {
		errs = append(errs, "no content types")
	}
	for _, ct := range p.ContentTypes {
		if ct == "" || strings.ContainsAny(ct, " \t\r\n;,") || strings.Count(ct, "/") != 1 || ct != strings.ToLower(ct) {
			errs = append(errs, fmt.Sprintf("content type %q must be a lower-case type/subtype with no parameters", ct))
		}
	}
	if len(p.Checksums) == 0 {
		errs = append(errs, "no checksum algorithm")
	}
	for i, a := range p.Checksums {
		if !a.known() {
			errs = append(errs, fmt.Sprintf("unknown checksum algorithm %q", a))
		} else if slices.Contains(p.Checksums[:i], a) {
			errs = append(errs, fmt.Sprintf("checksum algorithm %q listed twice", a))
		}
	}
	schema, table, ok := strings.Cut(p.CatalogTable, ".")
	if !ok || !identifierRE.MatchString(schema) || !identifierRE.MatchString(table) {
		errs = append(errs, fmt.Sprintf("catalog table %q must be schema.table", p.CatalogTable))
	}
	if !identifierRE.MatchString(p.CatalogID) {
		errs = append(errs, fmt.Sprintf("catalog ID column %q must be a lower-case identifier", p.CatalogID))
	}
	if p.URLLifetime < 0 || p.URLLifetime > DefaultURLLifetime {
		errs = append(errs, fmt.Sprintf("URL lifetime %s must be at most %s", p.URLLifetime, DefaultURLLifetime))
	}
	if len(errs) > 0 {
		return fmt.Errorf("purpose %s: %s", p, strings.Join(errs, "; "))
	}
	return nil
}

// Registry holds every purpose an instance has, so services open their
// buckets and later tooling (cleanup) finds every bucket and catalog table.
type Registry struct {
	mu       sync.Mutex
	purposes []Purpose
}

// Register adds a purpose. It refuses an invalid purpose, a module and
// purpose pair already registered, and a pair whose bucket URL setting
// would collide with another's (land-use/x and land/use-x both name
// ..._LAND_USE_X_BUCKET_URL).
func (r *Registry) Register(p Purpose) error {
	if err := p.validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, q := range r.purposes {
		if q.Module == p.Module && q.Name == p.Name {
			return fmt.Errorf("purpose %s is already registered", p)
		}
		if q.settingSuffix() == p.settingSuffix() {
			return fmt.Errorf("purpose %s has the same bucket URL setting as %s", p, q)
		}
	}
	p.ContentTypes = slices.Clone(p.ContentTypes)
	p.Checksums = slices.Clone(p.Checksums)
	p.BucketNeeds = slices.Clone(p.BucketNeeds)
	r.purposes = append(r.purposes, p)
	return nil
}

// Purposes returns the registered purposes in registration order.
func (r *Registry) Purposes() []Purpose {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.purposes)
}

// lookup returns the registered purpose with p's module and name.
func (r *Registry) lookup(module, name string) (Purpose, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, q := range r.purposes {
		if q.Module == module && q.Name == name {
			return q, true
		}
	}
	return Purpose{}, false
}
