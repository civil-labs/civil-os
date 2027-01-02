package modelingruns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"unicode/utf8"

	"github.com/apache/arrow-go/v18/parquet"
)

const (
	// A row is off if its gap ratio is more than maxGapRatio. A file is refused
	// if more than maxOffShare of a group's rows are off, and more than one is
	// (docs/archive/modeling-runs/spec.md, Adding up).
	maxGapRatio = 0.05
	maxOffShare = 0.01

	// weightTolerance is how far a row's weights may be from adding up to 1.
	weightTolerance = 0.00001
)

// Result is what's recorded of a run that passed.
type Result struct {
	// Groups are in the manifest's order.
	Groups []GroupResult
	// Rows is the number of rows in each Parquet file.
	Rows map[string]int64
}

// GroupResult is what was found in one model group.
type GroupResult struct {
	Parcels, NegativeValues, Sales int64
	// ParcelGaps and SaleGaps say how well the contributions add up. They're
	// nil if the run doesn't have the file.
	ParcelGaps, SaleGaps *Gaps
}

// Gaps are the differences between a group's values and what its contributions
// add up to.
type Gaps struct {
	LargestRatio float64
	RowsOff      int64
}

// Check checks a run's files against its manifest, which ParseManifest read,
// and against its dataset. known are problems already found, which it lists
// first. It returns what's wrong with the run, or the result if nothing is. An
// error means the check couldn't be made, and says nothing of the run.
func Check(ctx context.Context, m *Manifest, run Files, d *Dataset, known []Problem) (*Result, []Problem, error) {
	if m.DatasetID != d.ID {
		return nil, nil, fmt.Errorf("the run is of dataset %s, not %s", m.DatasetID, d.ID)
	}
	c := &checker{
		ctx: ctx, m: m, run: maps.Clone(run), d: d, groups: map[string]int32{},
		result:  Result{Groups: make([]GroupResult, len(m.ModelGroups)), Rows: map[string]int64{}},
		parcels: newSubject("parcel", filePredictions, &d.parcels),
		sales:   newSubject("sale", fileSales, &d.sales),
	}
	for _, x := range known {
		c.p.insert(&x)
	}
	for i, g := range m.ModelGroups {
		c.groups[g.Key] = int32(i)
	}
	for _, name := range c.p.checkFiles(m, slices.Sorted(maps.Keys(run))) {
		delete(c.run, name)
	}
	d.checkFields(&c.p, m)
	for _, step := range []func() error{
		c.checkSettings,
		// These say which rows the other files must have.
		c.checkPredictions, c.checkSales,
		c.checkAllocations,
		func() error { return c.checkContributions(fileContributionsParcel, c.parcels) },
		func() error { return c.checkContributions(fileContributionsSale, c.sales) },
		func() error { return c.checkFeatures(fileParcelFeatures, c.parcels) },
		func() error { return c.checkFeatures(fileSaleFeatures, c.sales) },
		func() error { return c.checkWeights(fileParcelWeights, c.parcels) },
		func() error { return c.checkWeights(fileSaleWeights, c.sales) },
	} {
		if err := step(); err != nil {
			return nil, nil, err
		}
	}
	if found := c.p.all(); len(found) > 0 {
		return nil, found, nil
	}
	return &c.result, nil, nil
}

type checker struct {
	ctx            context.Context
	m              *Manifest
	run            Files
	d              *Dataset
	p              problems
	groups         map[string]int32 // the manifest's groups, by key
	parcels, sales *subject
	areas          areaSet
	result         Result
}

// subject is what a file's rows are about: the run's parcels, or its sales.
type subject struct {
	what string // parcel or sale
	file string // the file that lists them
	ids  *idSet
	// listed is true once the list could be read.
	listed bool
	// grouped is true once their groups could be too.
	grouped bool
	// group is each one's model group, by its number in ids, or unlisted, or
	// noGroup if it's listed without a usable one.
	group []int32
	// value is what each one's contributions add up to, or NaN.
	value []float64
}

const (
	unlisted = -2
	noGroup  = -1
)

func newSubject(what, file string, ids *idSet) *subject {
	s := &subject{what: what, file: file, ids: ids, group: make([]int32, len(ids.ids)), value: make([]float64, len(ids.ids))}
	for i := range s.group {
		s.group[i], s.value[i] = unlisted, math.NaN()
	}
	return s
}

func (s *subject) idColumn() string { return s.what + "_id" }

// openedFile is a run's file whose footer has been checked.
type openedFile struct {
	*table
	name string
	// usable are the columns with the right name and type.
	usable map[string]tableColumn
	// keys says what each row is about, as a number in its subject's ids, or
	// -1 if that can't be told. It's nil until the ID column has been read.
	keys []int32
	// example names a row, for a problem.
	example func(row int) string
}

// open reads a file's footer and checks its columns. It returns nil if the run
// doesn't have the file or it can't be used.
func (c *checker) open(name string, maxRows int64) (*openedFile, error) {
	f := c.run[name]
	if f == nil {
		return nil, nil
	}
	t, err := openTable(c.ctx, f)
	if err != nil {
		return nil, c.report(name, err)
	}
	if n := len(t.columns); n > maxColumns {
		c.p.add(name, "has %d columns; the most allowed is %d", n, maxColumns)
		return nil, nil
	}
	if int64(t.rows) > maxRows {
		c.p.add(name, "has %d rows; this run and its dataset allow at most %d", t.rows, maxRows)
		return nil, nil
	}
	c.result.Rows[name] = int64(t.rows)

	o := &openedFile{table: t, name: name, usable: map[string]tableColumn{},
		example: func(row int) string { return fmt.Sprintf("row %d", row+1) }}
	wanted := map[string]columnDef{}
	for _, def := range fileDefOf(name).forRun(c.m) {
		wanted[def.name] = def
	}
	seen := map[string]bool{}
	for _, col := range t.columns {
		def, ok := wanted[col.name]
		field := name + "." + clip(col.name)
		switch {
		case seen[col.name]:
			c.p.add(field, "is in the file more than once")
			delete(o.usable, col.name)
		case !ok:
			c.p.add(field, "isn't a column this file should have")
		case col.index < 0 || !col.holds(def.kind):
			c.p.add(field, "is %s; it must be %s", col.typeName(), def.kind)
		default:
			o.usable[col.name] = col
		}
		seen[col.name] = true
	}
	for _, def := range fileDefOf(name).forRun(c.m) {
		if !seen[def.name] && !def.mayOmit {
			c.p.add(name+"."+def.name, "is missing")
		}
	}
	return o, nil
}

// report records an error that's the file's fault, and returns any other.
func (c *checker) report(field string, err error) error {
	var bad unusable
	if errors.As(err, &bad) {
		c.p.add(field, "%s", bad.msg)
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the run's %s: %w", field, err)
	}
	return nil
}

// eachRow reads a column's values for the rows with a key. Nulls are problems
// unless the column may have them. ok is false if the column isn't usable.
//
// The read functions of table differ only in their value's type.
func eachRow[T any](c *checker, f *openedFile, name string, nullable bool,
	read func(tableColumn, func(int, T, bool)) error, row func(i int, v T, null bool),
) (ok bool, err error) {
	col, ok := f.usable[name]
	if !ok || f.keys == nil {
		return false, nil
	}
	field := f.name + "." + name
	nulls := c.p.tally(field, "is null")
	err = read(col, func(i int, v T, null bool) {
		switch {
		case f.keys[i] < 0:
		case null && !nullable:
			nulls.row(func() string { return f.example(i) })
		default:
			row(i, v, null)
		}
	})
	if err != nil {
		return false, c.report(field, err)
	}
	return true, nil
}

// numbers reads a column of numbers. NaN and infinity are problems, and those
// rows are left out.
func (c *checker) numbers(f *openedFile, name string, nullable bool, row func(i int, v float64, null bool)) (bool, error) {
	bad := c.p.tally(f.name+"."+name, "isn't a finite number")
	return eachRow(c, f, name, nullable, f.readNumbers, func(i int, v float64, null bool) {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			bad.row(func() string { return f.example(i) })
			return
		}
		row(i, v, null)
	})
}

// texts reads a column of text. A value is only valid during the call.
func (c *checker) texts(f *openedFile, name string, nullable bool, row func(i int, v []byte)) (bool, error) {
	bad := c.p.tally(f.name+"."+name, "isn't valid UTF-8")
	return eachRow(c, f, name, nullable, func(col tableColumn, row func(int, parquet.ByteArray, bool)) error {
		return readColumn(f.table, col, row)
	}, func(i int, v parquet.ByteArray, null bool) {
		switch {
		case null:
		case !utf8.Valid(v):
			bad.row(func() string { return f.example(i) })
		default:
			row(i, v)
		}
	})
}

func (c *checker) booleans(f *openedFile, name string, nullable bool, row func(i int, v bool)) (bool, error) {
	return eachRow(c, f, name, nullable, func(col tableColumn, row func(int, bool, bool)) error {
		return readColumn(f.table, col, row)
	}, func(i int, v, null bool) { row(i, v) })
}

// readKeys reads the file's ID column into keys. unknown counts the IDs that
// aren't in the dataset. check returns what's wrong with a row about n, or nil.
func (c *checker) readKeys(f *openedFile, s *subject, unknown *tally, check func(n int32) *tally) (bool, error) {
	col, ok := f.usable[s.idColumn()]
	if !ok {
		return false, nil
	}
	field := f.name + "." + s.idColumn()
	var (
		nulls     = c.p.tally(field, "is null")
		malformed = c.p.tally(field, "isn't an ID: a lower-case UUID with hyphens")
		keys      = make([]int32, f.rows)
	)
	err := readColumn(f.table, col, func(i int, v parquet.ByteArray, null bool) {
		keys[i] = -1
		if null {
			nulls.row(func() string { return f.example(i) })
			return
		}
		id, ok := parseID(v)
		if !ok {
			malformed.row(func() string { return clip(string(v)) })
			return
		}
		n, ok := s.ids.numbers[id]
		if !ok {
			unknown.row(id.String)
			return
		}
		if bad := check(n); bad != nil {
			bad.row(id.String)
			return
		}
		keys[i] = n
	})
	if err != nil {
		return false, c.report(field, err)
	}
	f.keys = keys
	f.example = func(row int) string { return s.ids.ids[keys[row]].String() }
	return true, nil
}

// readList reads the file that lists the subject: its IDs, which must be
// unique, and their groups.
func (c *checker) readList(f *openedFile, s *subject, check func(n int32) *tally) error {
	field := f.name + "." + s.idColumn()
	twice := c.p.tally(field, "is there more than once")
	ok, err := c.readKeys(f, s, c.p.tally(field, "isn't in the dataset"), func(n int32) *tally {
		if s.group[n] != unlisted {
			return twice
		}
		s.group[n] = noGroup
		return check(n)
	})
	if err != nil || !ok {
		return err
	}
	s.listed = true
	unknown := c.p.tally(f.name+".model_group", "isn't one of the manifest's groups")
	s.grouped, err = c.texts(f, "model_group", false, func(i int, v []byte) {
		g, ok := c.groups[string(v)]
		if !ok {
			unknown.row(func() string { return f.example(i) })
			return
		}
		s.group[f.keys[i]] = g
	})
	return err
}

// readMatching reads the IDs of a file that must have a row for each of the
// subject, and no others.
func (c *checker) readMatching(f *openedFile, s *subject) (bool, error) {
	field := f.name + "." + s.idColumn()
	var (
		twice   = c.p.tally(field, "is there more than once")
		extra   = c.p.tally(field, "isn't in %s", s.file)
		missing = c.p.tally(field, "has no row for %ss that are in %s", s.what, s.file)
		seen    = make([]bool, len(s.ids.ids))
	)
	ok, err := c.readKeys(f, s, extra, func(n int32) *tally {
		switch {
		case seen[n]:
			return twice
		case s.listed && s.group[n] == unlisted:
			return extra
		}
		seen[n] = true
		return nil
	})
	if err != nil || !ok || !s.listed {
		return ok, err
	}
	for n, g := range s.group {
		if g != unlisted && !seen[n] {
			missing.row(s.ids.ids[n].String)
		}
	}
	return true, nil
}

func (c *checker) checkSettings() error {
	f := c.run[fileSettings]
	if f == nil {
		return nil
	}
	if f.Size() > MaxSettingsSize {
		c.p.add(fileSettings, "is over %d bytes", MaxSettingsSize)
		return nil
	}
	data, err := io.ReadAll(io.NewSectionReader(f, 0, f.Size()))
	if err != nil {
		return fmt.Errorf("read the run's settings: %w", err)
	}
	if !json.Valid(data) || !bytes.HasPrefix(bytes.TrimLeft(data, " \t\r\n"), []byte("{")) {
		c.p.add(fileSettings, "must be a JSON object")
	}
	return nil
}

func (c *checker) checkPredictions() error {
	s := c.parcels
	f, err := c.open(s.file, int64(len(s.ids.ids)))
	if f == nil {
		return err
	}
	notInEffect := c.p.tally(s.file+".parcel_id", "isn't in effect on the dataset's legal date")
	if err := c.readList(f, s, func(n int32) *tally {
		if !c.d.inEffect[n] {
			return notInEffect
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := c.numbers(f, "value", false, func(i int, v float64, _ bool) {
		n := f.keys[i]
		s.value[n] = v
		if g := s.group[n]; g >= 0 && v < 0 {
			c.result.Groups[g].NegativeValues++
		}
	}); err != nil {
		return err
	}
	for _, g := range s.group {
		if g >= 0 {
			c.result.Groups[g].Parcels++
		}
	}
	if s.grouped {
		for i, g := range c.result.Groups {
			if g.Parcels == 0 {
				c.p.add(fmt.Sprintf("%s.model_groups[%d]", fileManifest, i), "has no parcels in %s", s.file)
			}
		}
	}
	return c.readAreas(f)
}

func (c *checker) checkSales() error {
	s := c.sales
	f, err := c.open(s.file, int64(len(s.ids.ids)))
	if f == nil {
		return err
	}
	if err := c.readList(f, s, func(int32) *tally { return nil }); err != nil {
		return err
	}
	for _, g := range s.group {
		if g >= 0 {
			c.result.Groups[g].Sales++
		}
	}

	type sale struct{ priced, folded, heldOut, studied, vacant bool }
	rows := make([]sale, f.rows)
	_, hasHeldOut := f.usable["held_out_value"]
	priced, err := c.numbers(f, "adjusted_price", true, func(i int, _ float64, null bool) { rows[i].priced = !null })
	if err != nil {
		return err
	}
	folded, err := eachRow(c, f, "fold", true, func(col tableColumn, row func(int, int32, bool)) error {
		return readColumn(f.table, col, row)
	}, func(i int, _ int32, null bool) { rows[i].folded = !null })
	if err != nil {
		return err
	}
	badHeldOut := make([]bool, f.rows) // neither null nor a usable number
	for i := range badHeldOut {
		badHeldOut[i] = hasHeldOut
	}
	heldOut, err := c.numbers(f, "held_out_value", true, func(i int, _ float64, null bool) {
		rows[i].heldOut, badHeldOut[i] = !null, false
	})
	if err != nil {
		return err
	}
	// The column may be left out. One that's there and can't be used is
	// already a problem, and says nothing of its rows.
	heldOut = heldOut || !slices.ContainsFunc(f.columns, func(c tableColumn) bool { return c.name == "held_out_value" })
	studied, err := c.booleans(f, "in_ratio_study", false, func(i int, v bool) { rows[i].studied = v })
	if err != nil {
		return err
	}
	vacant, err := c.booleans(f, "is_vacant", false, func(i int, v bool) { rows[i].vacant = v })
	if err != nil {
		return err
	}

	var (
		noValue   = c.p.tally(s.file+".held_out_value", "is missing for sales in the ratio study")
		noFold    = c.p.tally(s.file+".fold", "is null for sales with a held_out_value")
		improved  = c.p.tally(s.file+".in_ratio_study", "is true for sales that aren't vacant, in a land run")
		notVacant = c.p.tally(s.file+".is_vacant", "is false, but land_method is %s", LandMethodVacantSales)
		noPrice   = c.p.tally(s.file+".adjusted_price", "is null for sales that aren't vacant, and land_method needs the buildings taken out of their prices")
	)
	for i, r := range rows {
		if f.keys == nil || f.keys[i] < 0 {
			continue
		}
		name := func() string { return f.example(i) }
		if studied && heldOut && r.studied && !r.heldOut && !badHeldOut[i] {
			noValue.row(name)
		}
		if heldOut && folded && r.heldOut && !r.folded {
			noFold.row(name)
		}
		if !vacant || r.vacant {
			continue
		}
		if studied && c.m.isLand() && r.studied {
			improved.row(name)
		}
		if c.m.landMethodIs(LandMethodVacantSales) {
			notVacant.row(name)
		}
		if priced && c.m.landMethodIs(LandMethodResidual, LandMethodAllocation) && !r.priced {
			noPrice.row(name)
		}
	}
	return nil
}

// areaSet is the allocation areas named in predictions.
type areaSet struct {
	read    bool
	numbers map[string]int
	names   []string
	size    int
}

func (c *checker) readAreas(f *openedFile) error {
	if !isAllocation(c.m) {
		return nil
	}
	a := &c.areas
	a.numbers = map[string]int{}
	tooLong := false
	ok, err := c.texts(f, "allocation_area", false, func(_ int, v []byte) {
		if _, known := a.numbers[string(v)]; known || tooLong {
			return
		}
		// Each name is kept, so together they're part of what the column takes.
		if a.size += len(v); a.size > maxColumnMemory {
			tooLong = true
			return
		}
		a.numbers[string(v)] = len(a.names)
		a.names = append(a.names, string(v))
	})
	if tooLong {
		c.p.add(f.name+".allocation_area", "%v", errColumnMemory)
	}
	a.read = ok && !tooLong
	return err
}

func (c *checker) checkAllocations() error {
	f, err := c.open(fileAllocations, int64(len(c.parcels.ids.ids)))
	if f == nil {
		return err
	}
	// The area is this file's key.
	col, ok := f.usable["allocation_area"]
	if !ok || !c.areas.read {
		return nil
	}
	const field = fileAllocations + ".allocation_area"
	var (
		a       = &c.areas
		nulls   = c.p.tally(field, "is null")
		twice   = c.p.tally(field, "is there more than once")
		extra   = c.p.tally(field, "isn't in %s", filePredictions)
		missing = c.p.tally(field, "has no row for areas that are in %s", filePredictions)
		seen    = make([]bool, len(a.names))
		keys    = make([]int32, f.rows)
	)
	err = readColumn(f.table, col, func(i int, v parquet.ByteArray, null bool) {
		keys[i] = -1
		n, known := a.numbers[string(v)]
		name := func() string { return clip(string(v)) }
		switch {
		case null:
			nulls.row(func() string { return f.example(i) })
		case !known:
			extra.row(name)
		case seen[n]:
			twice.row(name)
		default:
			seen[n], keys[i] = true, int32(n)
		}
	})
	if err != nil {
		return c.report(field, err)
	}
	f.keys = keys
	f.example = func(row int) string { return clip(a.names[keys[row]]) }
	for n, ok := range seen {
		if !ok {
			missing.row(func() string { return clip(a.names[n]) })
		}
	}

	share := c.p.tally(fileAllocations+".land_share", "must be more than 0, and at most 1")
	if _, err := c.numbers(f, "land_share", false, func(i int, v float64, _ bool) {
		if v <= 0 || v > 1 {
			share.row(func() string { return f.example(i) })
		}
	}); err != nil {
		return err
	}
	for _, name := range []string{"typical_value", "typical_land_area_sq_m"} {
		bad := c.p.tally(fileAllocations+"."+name, "must be more than 0")
		if _, err := c.numbers(f, name, false, func(i int, v float64, _ bool) {
			if v <= 0 {
				bad.row(func() string { return f.example(i) })
			}
		}); err != nil {
			return err
		}
	}
	return nil
}

func (c *checker) checkContributions(name string, s *subject) error {
	f, err := c.open(name, int64(len(s.ids.ids)))
	if f == nil {
		return err
	}
	ok, err := c.readMatching(f, s)
	if err != nil || !ok {
		return err
	}
	var (
		sums = make([]float64, len(s.ids.ids))
		// read counts the columns with a usable value in each row. A row that
		// lacks one is already a problem, and isn't added up.
		read     = make([]int32, len(s.ids.ids))
		expected = int32(1 + len(c.m.Variables))
	)
	add := func(i int, v float64, _ bool) {
		n := f.keys[i]
		sums[n] += v // a null reads as 0
		read[n]++
	}
	if _, err := c.numbers(f, "base_value", false, add); err != nil {
		return err
	}
	if s == c.sales {
		if _, err := c.numbers(f, "prediction", false, func(i int, v float64, _ bool) { s.value[f.keys[i]] = v }); err != nil {
			return err
		}
	}
	for _, v := range c.m.Variables {
		nulls := newNullCount(len(c.m.ModelGroups))
		ok, err := c.numbers(f, v.Name, true, func(i int, v float64, null bool) {
			add(i, v, null)
			if g := s.group[f.keys[i]]; g >= 0 {
				nulls.row(g, f.keys[i], null)
			}
		})
		if err != nil {
			return err
		}
		if ok {
			nulls.report(c, name+"."+v.Name, s)
		}
	}
	c.addUp(name, s, func(n int) (float64, bool) { return sums[n], read[n] == expected && !math.IsNaN(s.value[n]) })
	return nil
}

// nullCount finds the groups where a variable is null in some rows only.
type nullCount struct {
	nulls, values []int64
	examples      [][]int32
}

func newNullCount(groups int) *nullCount {
	return &nullCount{make([]int64, groups), make([]int64, groups), make([][]int32, groups)}
}

func (x *nullCount) row(group, n int32, null bool) {
	if !null {
		x.values[group]++
		return
	}
	x.nulls[group]++
	if len(x.examples[group]) < maxExamples {
		x.examples[group] = append(x.examples[group], n)
	}
}

func (x *nullCount) report(c *checker, field string, s *subject) {
	for g, n := range x.nulls {
		if n == 0 || x.values[g] == 0 {
			continue
		}
		p := Problem{Field: field, Rows: n, Message: fmt.Sprintf(
			"is null in some rows of group %q and not in others; a group uses a variable in all its rows or none", clip(c.m.ModelGroups[g].Key))}
		for _, e := range x.examples[g] {
			p.Examples = append(p.Examples, s.ids.ids[e].String())
		}
		c.p.insert(&p)
	}
}

// addUp compares each row's value with what its contributions add up to. sum
// says whether the row could be added up.
func (c *checker) addUp(name string, s *subject, sum func(n int) (float64, bool)) {
	gaps := make([]Gaps, len(c.m.ModelGroups))
	rows := make([]int64, len(gaps))
	off := make([]Problem, len(gaps))
	for n, g := range s.group {
		total, ok := sum(n)
		if g < 0 || !ok {
			continue
		}
		rows[g]++
		ratio := math.Abs(s.value[n]-total) / max(math.Abs(s.value[n]), 1)
		if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
			ratio = math.MaxFloat64 // the sum is beyond what a double holds
		}
		gaps[g].LargestRatio = max(gaps[g].LargestRatio, ratio)
		if ratio > maxGapRatio {
			gaps[g].RowsOff++
			if len(off[g].Examples) < maxExamples {
				off[g].Examples = append(off[g].Examples, s.ids.ids[n].String())
			}
		}
	}
	for g := range gaps {
		if s == c.parcels {
			c.result.Groups[g].ParcelGaps = &gaps[g]
		} else {
			c.result.Groups[g].SaleGaps = &gaps[g]
		}
		if n := gaps[g].RowsOff; n > 1 && float64(n) > maxOffShare*float64(rows[g]) {
			off[g].Field, off[g].Rows = name, n
			off[g].Message = fmt.Sprintf(
				"doesn't add up in group %q: base_value and the contributions are more than 5%% from the value in %d of %d rows, and %.3g%% in the worst",
				clip(c.m.ModelGroups[g].Key), n, rows[g], gaps[g].LargestRatio*100)
			c.p.insert(&off[g])
		}
	}
}

func (c *checker) checkFeatures(name string, s *subject) error {
	f, err := c.open(name, int64(len(s.ids.ids)))
	if f == nil {
		return err
	}
	ok, err := c.readMatching(f, s)
	if err != nil || !ok {
		return err
	}
	for _, v := range c.m.runVariables() {
		switch v.Type {
		case TypeNumber:
			_, err = c.numbers(f, v.Name, true, func(int, float64, bool) {})
		case TypeString:
			_, err = c.texts(f, v.Name, true, func(int, []byte) {})
		case TypeBoolean:
			_, err = c.booleans(f, v.Name, true, func(int, bool) {})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *checker) checkWeights(name string, s *subject) error {
	most := 0
	for _, g := range c.m.ModelGroups {
		if g.weighted() {
			most = max(most, len(g.Models))
		}
	}
	// A weight's row and model are held together in 8 bytes, which count
	// towards what the column takes.
	f, err := c.open(name, min(int64(len(s.ids.ids))*int64(most), maxColumnMemory/8))
	if f == nil || !s.listed {
		return err
	}
	field := name + "." + s.idColumn()
	var (
		extra      = c.p.tally(field, "isn't in %s", s.file)
		unweighted = c.p.tally(field, "is in a group that isn't a %s, %s or %s ensemble, so it has no weights here",
			EnsembleMedian, EnsembleMean, EnsembleLocal)
	)
	ok, err := c.readKeys(f, s, extra, func(n int32) *tally {
		switch g := s.group[n]; {
		case g == unlisted:
			return extra
		case g >= 0 && !c.m.ModelGroups[g].weighted():
			return unweighted
		}
		return nil
	})
	if err != nil || !ok {
		return err
	}

	models := make([]map[string]int, len(c.m.ModelGroups))
	for g := range models {
		models[g] = map[string]int{}
		for i, model := range c.m.ModelGroups[g].Models {
			models[g][model] = i
		}
	}
	unknown := c.p.tally(name+".model", "isn't one of the group's models")
	pairs := make([]uint64, 0, f.rows)
	if _, err := c.texts(f, "model", false, func(i int, v []byte) {
		n := f.keys[i]
		g := s.group[n]
		if g < 0 {
			return
		}
		model, ok := models[g][string(v)]
		if !ok {
			unknown.row(func() string { return f.example(i) })
			return
		}
		pairs = append(pairs, uint64(n)<<32|uint64(model))
	}); err != nil {
		return err
	}
	slices.Sort(pairs)
	twice := c.p.tally(name+".model", "has more than one weight for the same %s", s.what)
	for i := 1; i < len(pairs); i++ {
		if pairs[i] == pairs[i-1] {
			twice.row(s.ids.ids[pairs[i]>>32].String)
		}
	}

	var (
		sums   = make([]float64, len(s.ids.ids))
		wrong  = make([]bool, len(s.ids.ids)) // has a weight that can't be used
		limits = c.p.tally(name+".weight", "must be more than 0, and at most 1")
	)
	ok, err = c.numbers(f, "weight", false, func(i int, v float64, _ bool) {
		n := f.keys[i]
		if v <= 0 || v > 1 {
			limits.row(func() string { return f.example(i) })
			wrong[n] = true
			return
		}
		sums[n] += v
	})
	if err != nil {
		return err
	}
	var (
		none   = c.p.tally(field, "has no weights for %ss that are in %s", s.what, s.file)
		not1   = c.p.tally(name+".weight", "doesn't add up to 1 for the %s", s.what)
		inFile = make([]bool, len(s.ids.ids))
	)
	for _, n := range f.keys {
		if n >= 0 {
			inFile[n] = true
		}
	}
	for n, g := range s.group {
		if g < 0 || !c.m.ModelGroups[g].weighted() {
			continue
		}
		switch {
		case !inFile[n]:
			none.row(s.ids.ids[n].String)
		case ok && !wrong[n] && math.Abs(sums[n]-1) > weightTolerance:
			not1.row(s.ids.ids[n].String)
		}
	}
	return nil
}
