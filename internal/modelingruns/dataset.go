package modelingruns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/schema"
	"github.com/google/uuid"
)

// Files are a run's or a dataset's files, by name without the extension.
type Files map[string]File

// The dataset's files that a run is checked against.
const (
	datasetManifest    = "manifest"
	datasetParcels     = "parcels"
	datasetSales       = "sales"
	datasetDefinitions = "neighborhood_definitions"
)

// DatasetFiles lists the files OpenDataset needs.
func DatasetFiles() []string {
	return []string{datasetManifest, datasetParcels, datasetSales, datasetDefinitions}
}

// idSet numbers IDs from 0, so that what's known of each can go in a slice and
// its 16 bytes are held once.
type idSet struct {
	numbers map[uuid.UUID]int32
	ids     []uuid.UUID
}

func (s *idSet) add(id uuid.UUID) int32 {
	n, ok := s.numbers[id]
	if !ok {
		n = int32(len(s.ids))
		s.numbers[id] = n
		s.ids = append(s.ids, id)
	}
	return n
}

// Dataset is what a run is checked against.
type Dataset struct {
	ID uuid.UUID
	// columns holds each file's columns and their types, as the dataset's
	// manifest names them.
	columns map[string]map[string]string
	parcels idSet
	// inEffect says whether each parcel has a version on the legal date. The
	// others are in the dataset for their sales.
	inEffect    []bool
	sales       idSet
	definitions idSet
}

// OpenDataset reads what's needed of a dataset's files, which are those that
// DatasetFiles lists. civil-os wrote them, so any fault is an error.
func OpenDataset(ctx context.Context, files Files) (*Dataset, error) {
	for _, name := range DatasetFiles() {
		if files[name] == nil {
			return nil, fmt.Errorf("the dataset has no %s", name)
		}
	}
	d := &Dataset{columns: map[string]map[string]string{}}
	legalAsOf, err := d.readManifest(files[datasetManifest])
	if err != nil {
		return nil, fmt.Errorf("dataset manifest: %w", err)
	}
	if err := d.readParcels(ctx, files[datasetParcels], legalAsOf); err != nil {
		return nil, fmt.Errorf("dataset parcels: %w", err)
	}
	if d.sales, err = readIDs(ctx, files[datasetSales], "sale_id"); err != nil {
		return nil, fmt.Errorf("dataset sales: %w", err)
	}
	if d.definitions, err = readIDs(ctx, files[datasetDefinitions], "neighborhood_definition_id"); err != nil {
		return nil, fmt.Errorf("dataset neighborhood definitions: %w", err)
	}
	return d, nil
}

func (d *Dataset) readManifest(f File) (legalAsOf time.Time, err error) {
	data, err := io.ReadAll(io.NewSectionReader(f, 0, f.Size()))
	if err != nil {
		return legalAsOf, err
	}
	var m struct {
		DatasetID uuid.UUID `json:"dataset_id"`
		LegalAsOf time.Time `json:"legal_as_of"`
		Files     []struct {
			Name    string `json:"name"`
			Columns []struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"columns"`
		} `json:"files"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return legalAsOf, err
	}
	if m.DatasetID == uuid.Nil || m.LegalAsOf.IsZero() {
		return legalAsOf, errors.New("it has no dataset_id or legal_as_of")
	}
	d.ID = m.DatasetID
	for _, f := range m.Files {
		columns := map[string]string{}
		for _, c := range f.Columns {
			columns[c.Name] = c.Type
		}
		d.columns[f.Name] = columns
	}
	return m.LegalAsOf, nil
}

func (d *Dataset) readParcels(ctx context.Context, f File, legalAsOf time.Time) error {
	t, err := openTable(ctx, f)
	if err != nil {
		return err
	}
	d.parcels = idSet{numbers: make(map[uuid.UUID]int32, t.rows)}
	rows := make([]int32, 0, t.rows) // each version's parcel
	if err := t.readIDs("parcel_id", func(id uuid.UUID) { rows = append(rows, d.parcels.add(id)) }); err != nil {
		return err
	}
	covers := make([]bool, t.rows)
	for i := range covers {
		covers[i] = true
	}
	// A version is in effect from valid_from until just before valid_to. Null
	// is open.
	at := legalAsOf.UnixMicro()
	if err := t.readTimes("valid_from", func(i int, v int64, null bool) { covers[i] = covers[i] && (null || v <= at) }); err != nil {
		return err
	}
	if err := t.readTimes("valid_to", func(i int, v int64, null bool) { covers[i] = covers[i] && (null || at < v) }); err != nil {
		return err
	}
	d.inEffect = make([]bool, len(d.parcels.ids))
	for i, n := range rows {
		d.inEffect[n] = d.inEffect[n] || covers[i]
	}
	return nil
}

func readIDs(ctx context.Context, f File, column string) (idSet, error) {
	t, err := openTable(ctx, f)
	if err != nil {
		return idSet{}, err
	}
	s := idSet{numbers: make(map[uuid.UUID]int32, t.rows)}
	return s, t.readIDs(column, func(id uuid.UUID) { s.add(id) })
}

// column finds a dataset file's column.
func (t *table) column(name string) (tableColumn, error) {
	for _, c := range t.columns {
		if c.name == name && c.index >= 0 {
			return c, nil
		}
	}
	return tableColumn{}, fmt.Errorf("it has no column %s", name)
}

func (t *table) readIDs(name string, each func(uuid.UUID)) error {
	c, err := t.column(name)
	if err != nil {
		return err
	}
	if !c.holds(kindID) {
		return fmt.Errorf("%s is %s", name, c.typeName())
	}
	bad := false
	err = readColumn(t, c, func(_ int, v parquet.ByteArray, _ bool) {
		id, ok := parseID(v)
		bad = bad || !ok
		each(id)
	})
	if err == nil && bad {
		err = fmt.Errorf("%s has a value that isn't an ID", name)
	}
	return err
}

// readTimes reads a column of times as microseconds since 1970.
func (t *table) readTimes(name string, row func(i int, v int64, null bool)) error {
	c, err := t.column(name)
	if err != nil {
		return err
	}
	if !c.descr.LogicalType().Equals(schema.NewTimestampLogicalType(true, schema.TimeUnitMicros)) {
		return fmt.Errorf("%s is %s", name, c.typeName())
	}
	return readColumn(t, c, row)
}

// checkFields checks that each variable's dataset field is one the dataset has
// and the format allows.
func (d *Dataset) checkFields(p *problems, m *Manifest) {
	for i, v := range m.Variables {
		if v.Field.Source != SourceDataset {
			continue
		}
		at := fmt.Sprintf("%s.variables[%d].field", fileManifest, i)
		name, column, _ := strings.Cut(v.Field.Name, ".")
		typ, found := d.columns[name][column]
		switch {
		case name != datasetParcels && name != "parcel_geometry" && name != "land_uses" && name != "land_use_types" &&
			name != "neighborhoods":
			p.add(at+".name", "is %q; it must be a column of parcels, parcel_geometry, land_uses, land_use_types or neighborhoods, written <file>.<column>",
				clip(v.Field.Name))
		case !found:
			p.add(at+".name", "is %q, which the dataset doesn't have", clip(v.Field.Name))
		case name == "parcel_geometry" && typ != "double" && typ != "int32" && !strings.HasPrefix(typ, "decimal"):
			p.add(at+".name", "is %q, which isn't a number", clip(v.Field.Name))
		}
		if id := v.Field.NeighborhoodDefinitionID; id != nil {
			if _, ok := d.definitions.numbers[*id]; !ok {
				p.add(at+".neighborhood_definition_id", "is %s, which the dataset doesn't have", id)
			}
		}
	}
}
