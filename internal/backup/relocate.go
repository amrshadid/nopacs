// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/server"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Where a restore reads the storages. A restored installation reads each
// storage where its own settings and storage rows say: a directory storage
// under the root storage.directory-roots names by absolute path, an S3
// storage at the endpoint and bucket its row holds. Neither can be changed
// once the installation runs (a root that holds a storage, and the place of
// a storage that holds a file, are refused), so a test restore on a machine
// that still reaches the original storages would read them, take their
// owner records one generation further, and fence the live installation. A
// Relocation points the restore at copies instead, applied to the restored
// databases before any owner record or storage is read: the two settings
// once the master is loaded, and each S3 storage's row as its tenant's
// database is loaded, so a reception the backup holds unfinished, which
// names its storage and keeps the port from moving it, does not stop the
// restore (the reconcile marks it lost after).
//
// A restore onto copies points every storage at one, or names each one it
// reads where the backup names it (Leave): a storage left out by
// oversight would be read at the original, its owner record taken from the
// live installation, which the copies were given to avoid.

// Relocation names copies of the storages a restore reads, and the restored
// installation keeps reading, in place of those the backup's installation
// names. The zero Relocation changes nothing.
type Relocation struct {
	// Roots are roots of storage.directory-roots, by name, each given the
	// path of the copy that stands for it.
	Roots []settings.DirectoryRoot
	// Endpoints are endpoints of storage.s3-endpoints moved to another URL:
	// the entry and every S3 storage at it.
	Endpoints []EndpointMove
	// Buckets are S3 storages given another bucket.
	Buckets []BucketMove
	// Leave are storages read where the backup names them though others
	// are pointed at copies, each named on purpose.
	Leave []StorageRef
}

// StorageRef names the storage Storage of the tenant named Tenant.
type StorageRef struct {
	Tenant, Storage string
}

// String returns the storage as "<tenant>/<storage>".
func (s StorageRef) String() string { return s.Tenant + "/" + s.Storage }

// EndpointMove moves an S3 endpoint the backup's installation lists, From,
// to To: its entry of storage.s3-endpoints keeps its flags but plain-http,
// which follows To's scheme, and every S3 storage at From is at To after.
type EndpointMove struct {
	From, To string
}

// BucketMove gives the S3 storage named Storage of the tenant named Tenant
// the bucket Bucket.
type BucketMove struct {
	Tenant, Storage, Bucket string
}

// Relocated is one change a Relocation made, for the report and the audit
// entry.
type Relocated struct {
	// What is "root", "endpoint" or "bucket".
	What string
	// Name is the root's name, or, for an endpoint or a bucket, the S3
	// storage moved, as "<tenant>/<storage>".
	Name string
	// From is the place the backup named; To the one given.
	From, To string
}

// IsZero reports whether r names nothing.
func (r Relocation) IsZero() bool {
	return !r.moves() && len(r.Leave) == 0
}

// moves reports whether r points any storage at a copy.
func (r Relocation) moves() bool {
	return len(r.Roots) > 0 || len(r.Endpoints) > 0 || len(r.Buckets) > 0
}

// places is what a restore's relocation is checked against: the two
// installation settings that say where storages may be, and each tenant's
// storages.
type places struct {
	roots, endpoints string
	// installation and keyCheck are the master's installation id and key
	// check, which a dry run of a restore checks the key file against as
	// the restore does once the master is loaded.
	installation, keyCheck string
	// storages are each tenant's storages, by the tenant's name: only the
	// fields that say where it is, how an S3 storage is reached, and
	// whether it is a replica's or a primary's are kept.
	storages map[string][]tenant.Storage
	// secrets are the sealed secret access keys of each tenant's S3
	// storages, by the tenant's name then the storage's, and owners the
	// owner generations each tenant's database holds, the same way: what a
	// dry run of a restore opens the storages and judges their owner
	// records with, writing no database.
	secrets map[string]map[string][]byte
	owners  map[string]map[string]tenant.StorageOwner
}

// placesRows collects places from the rows a backup holds, as Verify reads
// them: the master's settings and every tenant's storages.
type placesRows struct {
	p      places
	tenant string
}

// begin starts the section of the tenant named tenantName, or of the
// master when it is empty.
func (c *placesRows) begin(tenantName string) {
	c.tenant = tenantName
	if tenantName == "" {
		return
	}
	if c.p.storages == nil {
		c.p.storages = map[string][]tenant.Storage{}
		c.p.secrets = map[string]map[string][]byte{}
		c.p.owners = map[string]map[string]tenant.StorageOwner{}
	}
	if _, ok := c.p.storages[tenantName]; !ok {
		c.p.storages[tenantName] = nil
		c.p.secrets[tenantName] = map[string][]byte{}
		c.p.owners[tenantName] = map[string]tenant.StorageOwner{}
	}
}

// row takes one row of the section being read, of the master when tenant
// is empty.
func (c *placesRows) row(table string, cols []snapshot.Column, values []any) {
	value := func(name string) any {
		for i, col := range cols {
			if col.Name == name && i < len(values) {
				return values[i]
			}
		}
		return nil
	}
	at := func(name string) string {
		s, _ := value(name).(string)
		return s
	}
	switch {
	case c.tenant == "" && table == "settings":
		switch at("name") {
		case settings.StorageDirectoryRoots:
			c.p.roots = at("value")
		case settings.StorageS3Endpoints:
			c.p.endpoints = at("value")
		case server.InstallationIDSetting:
			c.p.installation = at("value")
		case server.KeyCheckSetting:
			c.p.keyCheck = at("value")
		}
	case c.tenant != "" && table == "storages":
		s := tenant.Storage{Name: at("name"), Type: tenant.StorageType(at("type")), ReplicaOf: at("replica_of")}
		s.Directory.Root, s.Directory.Path = at("dir_root"), at("dir_path")
		s.S3.Endpoint, s.S3.Bucket, s.S3.Prefix = at("s3_endpoint"), at("s3_bucket"), at("s3_prefix")
		s.S3.Region, s.S3.AccessKeyID = at("s3_region"), at("s3_access_key_id")
		s.S3.PathStyle, s.S3.KeepVersions = intOf(value("s3_path_style")) != 0, intOf(value("s3_keep_versions")) != 0
		c.p.storages[c.tenant] = append(c.p.storages[c.tenant], s)
		// The row's buffer may be read into again: the sealed bytes are
		// copied.
		if b, ok := value("s3_secret").([]byte); ok {
			c.p.secrets[c.tenant][s.Name] = slices.Clone(b)
		}
	case c.tenant != "" && table == "storage_owners":
		o := tenant.StorageOwner{Storage: at("storage"), Generation: intOf(value("generation")), Pending: intOf(value("pending")) != 0,
			Written: timeOf(value("written")), Previous: timeOf(value("previous"))}
		c.p.owners[c.tenant][o.Storage] = o
	}
}

// timeOf returns a time column's value: a time, or the microseconds SQLite
// keeps one as; the zero time for NULL or a column the backup has not.
func timeOf(v any) time.Time {
	switch x := v.(type) {
	case time.Time:
		return x.UTC()
	case int64:
		return time.UnixMicro(x).UTC()
	}
	return time.Time{}
}

// livePlaces reads places from databases a site restored itself, in place.
func livePlaces(ctx context.Context, m master.Store, tenants []openedTenant) (places, error) {
	var p places
	var err error
	if p.roots, err = settingOrEmpty(ctx, m, settings.StorageDirectoryRoots); err != nil {
		return p, err
	}
	if p.endpoints, err = settingOrEmpty(ctx, m, settings.StorageS3Endpoints); err != nil {
		return p, err
	}
	p.storages = map[string][]tenant.Storage{}
	for _, t := range tenants {
		pl, ok := t.store.(tenant.Pipeline)
		if !ok {
			return p, fault.New(fault.Internal, "backup: this database type cannot be reconciled")
		}
		ss, err := listStorages(ctx, pl)
		if err != nil {
			return p, err
		}
		p.storages[t.row.Name] = ss
	}
	return p, nil
}

// settingOrEmpty returns the installation's stored value of name, "" when
// none is stored (the default of both place settings lists nothing).
func settingOrEmpty(ctx context.Context, m master.Store, name string) (string, error) {
	v, err := m.Setting(ctx, name)
	if fault.KindOf(err) == fault.NotFound {
		return "", nil
	}
	return v, err
}

// check refuses, as Invalid and before anything is written, a relocation
// that names a root, an endpoint, a tenant or a storage the backup does not
// hold, names one twice, or would leave the installation's place settings
// against their rules (two roots nesting, two entries spelling one
// endpoint); one that moves a replica or a primary with replicas, whose
// place changes only by a switch, or leaves two S3 storages of a tenant
// overlapping; and one that points some storages at copies and leaves
// another neither pointed at one nor named to stay (Leave). It returns the
// settings' values after.
func (r Relocation) check(p places) (roots settings.DirectoryRoots, endpoints settings.S3Endpoints, err error) {
	if roots, err = r.newRoots(p.roots); err != nil {
		return nil, nil, err
	}
	if endpoints, err = r.newEndpoints(p.endpoints); err != nil {
		return nil, nil, err
	}
	for _, mv := range r.Endpoints {
		from, _ := tenant.NormalizeEndpoint(mv.From)
		for name, ss := range p.storages {
			for _, s := range ss {
				if s.Type != tenant.StorageS3 {
					continue
				}
				if n, _ := tenant.NormalizeEndpoint(s.S3.Endpoint); n == from {
					if err := movable(p.storages[name], s, name); err != nil {
						return nil, nil, err
					}
				}
			}
		}
	}
	if err := r.checkBuckets(p); err != nil {
		return nil, nil, err
	}
	if err := r.checkCovered(p); err != nil {
		return nil, nil, err
	}
	if err := r.checkOverlap(p); err != nil {
		return nil, nil, err
	}
	return roots, endpoints, nil
}

// checkBuckets is check of the bucket moves.
func (r Relocation) checkBuckets(p places) error {
	seen := map[string]bool{}
	for _, b := range r.Buckets {
		ref := b.Tenant + "/" + b.Storage
		if seen[ref] {
			return relocationInvalid("--s3-bucket names the storage " + ref + " twice")
		}
		seen[ref] = true
		ss, ok := p.storages[b.Tenant]
		if !ok {
			return relocationInvalid("--s3-bucket names the tenant " + b.Tenant + ", which the backup does not hold")
		}
		i := slices.IndexFunc(ss, func(s tenant.Storage) bool { return s.Name == b.Storage })
		if i < 0 || ss[i].Type != tenant.StorageS3 {
			return relocationInvalid("--s3-bucket names " + ref + ", which is not an S3 storage of the backup")
		}
		if err := movable(ss, ss[i], b.Tenant); err != nil {
			return err
		}
		if err := checkBucket(b.Bucket); err != nil {
			return relocationInvalid("--s3-bucket " + ref + ": " + fault.Message(err))
		}
	}
	return nil
}

// covered reports whether r points the storage s at a copy: a directory
// storage under a root it moves, an S3 storage at an endpoint it moves or
// given a bucket.
func (r Relocation) covered(tenantName string, s tenant.Storage) bool {
	switch s.Type {
	case tenant.StorageDirectory:
		return slices.ContainsFunc(r.Roots, func(x settings.DirectoryRoot) bool { return x.Name == s.Directory.Root })
	case tenant.StorageS3:
		endpoint, _ := tenant.NormalizeEndpoint(s.S3.Endpoint)
		for _, mv := range r.Endpoints {
			if from, _ := tenant.NormalizeEndpoint(mv.From); from == endpoint {
				return true
			}
		}
		return slices.ContainsFunc(r.Buckets, func(b BucketMove) bool { return b.Tenant == tenantName && b.Storage == s.Name })
	}
	return false
}

// checkCovered refuses storages named to stay that the backup does not
// hold, that are named twice or that r points at a copy all the same; a
// Leave with nothing pointed at a copy; and, when r points any storage at a
// copy, every storage neither pointed at one nor named to stay, naming
// each.
func (r Relocation) checkCovered(p places) error {
	leave := map[StorageRef]bool{}
	for _, l := range r.Leave {
		if leave[l] {
			return relocationInvalid("--leave-storage names the storage " + l.String() + " twice")
		}
		leave[l] = true
		ss, ok := p.storages[l.Tenant]
		i := slices.IndexFunc(ss, func(s tenant.Storage) bool { return s.Name == l.Storage })
		if !ok || i < 0 {
			return relocationInvalid("--leave-storage names " + l.String() + ", which is not a storage of the backup")
		}
		if r.covered(l.Tenant, ss[i]) {
			return relocationInvalid("--leave-storage names " + l.String() + ", which the other options point at a copy")
		}
	}
	if !r.moves() {
		if len(r.Leave) > 0 {
			return relocationInvalid("--leave-storage names a storage to read where the backup names it while others are read at copies; " +
				"with no copy named (--directory-root, --s3-endpoint, --s3-bucket) every storage is read there already")
		}
		return nil
	}
	var left []string
	for _, name := range slices.Sorted(maps.Keys(p.storages)) {
		for _, s := range p.storages[name] {
			ref := StorageRef{Tenant: name, Storage: s.Name}
			if !r.covered(name, s) && !leave[ref] {
				left = append(left, ref.String())
			}
		}
	}
	if len(left) == 0 {
		return nil
	}
	shown := left
	if len(shown) > maxDisagreements {
		shown = shown[:maxDisagreements]
	}
	list := strings.Join(shown, ", ")
	if len(left) > len(shown) {
		list += " and " + strconv.Itoa(len(left)-len(shown)) + " more"
	}
	return relocationInvalid("a restore onto copies reads every storage at a copy, and these would be read, and their owner records " +
		"taken, where the backup names them: " + list + ". Point each at a copy too (--directory-root, --s3-endpoint, --s3-bucket), or " +
		"name each to read where the backup names it with --leave-storage TENANT/STORAGE")
}

// checkOverlap refuses a relocation after which two S3 storages of one
// tenant overlap (tenant.StoragesOverlap), which the tenant's database
// refuses of a storage it changes: each would see the other's objects as
// its own.
func (r Relocation) checkOverlap(p places) error {
	moves, _ := r.storageMoves(p)
	for _, name := range slices.Sorted(maps.Keys(p.storages)) {
		var after []tenant.Storage
		for _, s := range p.storages[name] {
			if s.Type != tenant.StorageS3 {
				continue
			}
			if mv, ok := moves[name][s.Name]; ok {
				s.S3.Endpoint, s.S3.Bucket = mv.endpointOr(s.S3.Endpoint), mv.bucketOr(s.S3.Bucket)
			}
			after = append(after, s)
		}
		for i := range after {
			for j := i + 1; j < len(after); j++ {
				if tenant.StoragesOverlap(after[i], after[j]) {
					return relocationInvalid("the storages " + name + "/" + after[i].Name + " and " + name + "/" + after[j].Name +
						" would overlap at the copies given: each would hold the other's objects")
				}
			}
		}
	}
	return nil
}

// newRoots returns the value of storage.directory-roots, stored as value,
// with the relocation's roots given their new paths, checked as the server
// checks a value set (settings.ParseDirectoryRoots, place.CheckRoots).
func (r Relocation) newRoots(value string) (settings.DirectoryRoots, error) {
	roots, err := settings.ParseDirectoryRoots(value)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "backup: the backup's storage.directory-roots "+err.Error())
	}
	if len(r.Roots) == 0 {
		return roots, nil
	}
	names := make([]string, len(roots))
	for i, x := range roots {
		names[i] = x.Name
	}
	out := slices.Clone(roots)
	seen := map[string]bool{}
	for _, mv := range r.Roots {
		if seen[mv.Name] {
			return nil, relocationInvalid("--directory-root names the root " + mv.Name + " twice")
		}
		seen[mv.Name] = true
		i := slices.IndexFunc(out, func(x settings.DirectoryRoot) bool { return x.Name == mv.Name })
		if i < 0 {
			return nil, relocationInvalid("--directory-root names the root " + mv.Name + ", which the backup's installation does not name; its roots are: " +
				orNone(strings.Join(names, ", ")))
		}
		out[i].Path = mv.Path
	}
	if _, err := settings.ParseDirectoryRoots(out.String()); err != nil {
		return nil, relocationInvalid("--directory-root gives storage.directory-roots a value that " + err.Error())
	}
	if err := place.CheckRoots(out); err != nil {
		return nil, relocationInvalid("--directory-root gives storage.directory-roots a value that " + fault.Message(err))
	}
	return out, nil
}

// newEndpoints returns the value of storage.s3-endpoints, stored as value,
// with the relocation's endpoints moved, checked as the server checks a
// value set (settings.ParseS3Endpoints, place.CheckEndpoints).
func (r Relocation) newEndpoints(value string) (settings.S3Endpoints, error) {
	entries, err := settings.ParseS3Endpoints(value)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "backup: the backup's storage.s3-endpoints "+err.Error())
	}
	if len(r.Endpoints) == 0 {
		return entries, nil
	}
	out := slices.Clone(entries)
	seen := map[string]bool{}
	for _, mv := range r.Endpoints {
		// A value refused is never echoed: an endpoint written with user
		// information (https://key:secret@host) carries a credential.
		from, err := tenant.NormalizeEndpoint(mv.From)
		if err != nil {
			return nil, relocationInvalid("--s3-endpoint: the endpoint moved from is refused: " + fault.Message(err))
		}
		to, err := tenant.NormalizeEndpoint(mv.To)
		if err != nil {
			return nil, relocationInvalid("--s3-endpoint: the endpoint moved to is refused: " + fault.Message(err))
		}
		if seen[from] {
			return nil, relocationInvalid("--s3-endpoint names the endpoint " + from + " twice")
		}
		seen[from] = true
		i := slices.IndexFunc(entries, func(e settings.S3Endpoint) bool {
			n, err := tenant.NormalizeEndpoint(e.URL)
			return err == nil && n == from
		})
		if i < 0 {
			return nil, relocationInvalid("--s3-endpoint names the endpoint " + from + ", which the backup's installation does not list in storage.s3-endpoints")
		}
		out[i].URL, out[i].PlainHTTP = to, strings.HasPrefix(to, "http://")
	}
	if _, err := settings.ParseS3Endpoints(out.String()); err != nil {
		return nil, relocationInvalid("--s3-endpoint gives storage.s3-endpoints a value that " + err.Error())
	}
	if err := place.CheckEndpoints(out); err != nil {
		return nil, relocationInvalid("--s3-endpoint gives storage.s3-endpoints a value that " + fault.Message(err))
	}
	return out, nil
}

// movable refuses a storage whose place changes only by a switch: a replica,
// or a primary with replicas (tenant.CheckStorageChange), which the
// tenant's database would refuse too, but only after the load.
func movable(all []tenant.Storage, s tenant.Storage, tenantName string) error {
	hasReplicas := slices.ContainsFunc(all, func(x tenant.Storage) bool { return x.ReplicaOf == s.Name })
	if err := tenant.CheckStorageChange(s, s, true, hasReplicas); err != nil {
		return relocationInvalid("the storage " + s.Name + " of the tenant " + tenantName + " cannot be pointed at a copy: " + fault.Message(err) +
			"; restore it where the backup names it, with the original out of reach")
	}
	return nil
}

// checkBucket applies the rule of an S3 bucket's name, the tenant's
// database's own (tenant.ApplyStorage), to bucket before anything is
// written: a storage's other fields are given values that pass, so only the
// bucket can fail.
func checkBucket(bucket string) error {
	stored := tenant.Storage{Name: "check", Type: tenant.StorageS3, S3: tenant.S3Storage{Endpoint: "https://s3.example.org", Region: "check",
		Bucket: "check", AccessKeyID: "check"}}
	_, _, err := tenant.ApplyStorage(stored, tenant.Storage{S3: tenant.S3Storage{Bucket: bucket}}, []tenant.StorageField{tenant.FieldS3Bucket})
	return err
}

// relocationInvalid is the Invalid refusal of a relocation.
func relocationInvalid(msg string) error {
	return fault.New(fault.Invalid, "backup: "+msg+"; nothing was written")
}
