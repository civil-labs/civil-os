package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/civil-labs/civil-os/internal/etag"
)

// A timeline is one table of legal rows that belong to a record: an
// address's attribute rows, or a parcel's attribute or geometry rows. An
// exclusion constraint keeps one record's rows from overlapping, so a row is
// named by its start. Every write to a timeline follows the pattern in
// docs/archive/address-writes/spec.md, so the code that finds rows, checks
// etags and moves bounds is shared (docs/archive/parcel-writes/plan.md, step 2.1).
type timeline struct {
	table string    // e.g. core.address_attributes
	rowID string    // the row's ID column
	owner string    // the column naming the record the row belongs to
	kind  etag.Kind // the kind of the rows' etags
	// scope, when set, is a second column a record's rows share: a parcel's
	// neighborhood rows under one definition (docs/archive/neighborhood-writes/plan.md,
	// finding 5). scopeID is its value; in sets it.
	scope   string
	scopeID int64
}

// in returns the timeline of the rows whose scope column is scopeID.
func (tl timeline) in(scopeID int64) timeline {
	tl.scopeID = scopeID
	return tl
}

// loadSQL selects a record's rows ($1), in the scope $2 when tl is scoped.
func (tl timeline) loadSQL() string {
	where := tl.owner + ` = $1`
	if tl.scope != "" {
		where += ` AND ` + tl.scope + ` = $2`
	}
	return `
		SELECT ` + tl.rowID + `, lower(legal_valid_range), upper(legal_valid_range), system_updated_at
		FROM ` + tl.table + `
		WHERE ` + where + `
		ORDER BY lower(legal_valid_range) NULLS FIRST`
}

// legalRow is one legal row: its bounds and version. from is nil when the
// row is unbounded below, and to is nil when it's open.
type legalRow struct {
	id       int64
	from, to *time.Time
	version  time.Time
}

// contains reports whether t falls in the row's [from, to).
func (r legalRow) contains(t time.Time) bool {
	return (r.from == nil || !t.Before(*r.from)) && (r.to == nil || t.Before(*r.to))
}

// startsAt reports whether the row starts at from (nil: unbounded below).
func (r legalRow) startsAt(from *time.Time) bool {
	if r.from == nil || from == nil {
		return r.from == nil && from == nil
	}
	return r.from.Equal(*from)
}

func describeStart(from *time.Time) string {
	if from == nil {
		return "an unbounded start"
	}
	return from.UTC().Format(time.RFC3339Nano)
}

// describeEnd is describeStart for an end, where nil means open.
func describeEnd(to *time.Time) string {
	if to == nil {
		return "open"
	}
	return to.UTC().Format(time.RFC3339Nano)
}

// load returns every legal row of a record in legal-time order. Records have
// few rows, so each write works on this slice.
func (tl timeline) load(ctx context.Context, tx pgx.Tx, ownerID int64) ([]legalRow, error) {
	args := []any{ownerID}
	if tl.scope != "" {
		args = append(args, tl.scopeID)
	}
	rows, err := tx.Query(ctx, tl.loadSQL(), args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (legalRow, error) {
		var a legalRow
		return a, r.Scan(&a.id, &a.from, &a.to, &a.version)
	})
}

// setRange moves a row's legal bounds to [from, to) (nil from: unbounded
// below; nil to: open). The history trigger keeps the old range.
func (tl timeline) setRange(ctx context.Context, tx pgx.Tx, rowID int64, from, to *time.Time, traceID string) error {
	_, err := tx.Exec(ctx, `
		UPDATE `+tl.table+` SET legal_valid_range = tstzrange($2, $3, '[)'), trace_id = $4
		WHERE `+tl.rowID+` = $1`, rowID, from, to, traceID)
	return err
}

// rowAt returns the row containing t, or nil.
func rowAt(rows []legalRow, t time.Time) *legalRow {
	for i := range rows {
		if rows[i].contains(t) {
			return &rows[i]
		}
	}
	return nil
}

// checkEtag checks an optional etag against the rows the write may act on
// (docs/archive/address-writes/spec.md, Concurrency). A malformed token, or
// one of another kind, is InvalidArgument. When the row it names is gone or
// has changed, the write is Aborted. When that row is current but isn't one
// of acceptable, or the write acts on no row, it's FailedPrecondition.
func (tl timeline) checkEtag(rows []legalRow, token *string, acceptable ...*legalRow) error {
	if token == nil {
		return nil
	}
	from, version, err := etag.Decode(tl.kind, *token)
	if err != nil {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("etag is malformed, or is the etag of another kind of row"))
	}
	var named *legalRow
	for i := range rows {
		if rows[i].startsAt(from) {
			named = &rows[i]
			break
		}
	}
	if named == nil || !named.version.Equal(version) {
		return connect.NewError(connect.CodeAborted,
			fmt.Errorf("the row starting at %s has changed since it was read", describeStart(from)))
	}
	var starts []string
	for _, r := range acceptable {
		if r == nil {
			continue
		}
		if r.id == named.id {
			return nil
		}
		starts = append(starts, describeStart(r.from))
	}
	if len(starts) == 0 {
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
			"the etag names the row starting at %s, but this write acts on no existing row: send no etag",
			describeStart(named.from)))
	}
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
		"the etag names the row starting at %s, but this write acts on the row starting at %s: read at the write's legal time and send that row's etag",
		describeStart(named.from), strings.Join(starts, " or ")))
}

// boundaryAt is what meets at a boundary B (docs/archive/address-writes/spec.md,
// MoveAddressBoundary): e is the row ending at B and l the row starting
// there, either of which may be nil. prev and next are the boundaries either
// side of B (nil: unbounded). afterRow is true when prev is the end of a row
// before a gap, rather than e's start or nothing.
type boundaryAt struct {
	e, l       *legalRow
	prev, next *time.Time
	afterRow   bool
}

// classify finds what meets at b. No row starting or ending there is
// FailedPrecondition, naming the nearest boundaries.
func classify(rows []legalRow, b time.Time) (boundaryAt, error) {
	var at boundaryAt
	for i := range rows {
		r := &rows[i]
		if r.to != nil && r.to.Equal(b) {
			at.e = r
		}
		if r.from != nil && r.from.Equal(b) {
			at.l = r
		}
	}
	if at.e == nil && at.l == nil {
		var before, after *time.Time
		for _, r := range rows {
			for _, t := range []*time.Time{r.from, r.to} {
				if t == nil {
					continue
				}
				if t.Before(b) && (before == nil || t.After(*before)) {
					before = t
				}
				if t.After(b) && (after == nil || t.Before(*after)) {
					after = t
				}
			}
		}
		near := []string{}
		for _, t := range []*time.Time{before, after} {
			if t != nil {
				near = append(near, describeStart(t))
			}
		}
		msg := fmt.Sprintf("no row starts or ends at %s", describeStart(&b))
		if len(near) > 0 {
			msg += "; the nearest boundaries are " + strings.Join(near, " and ")
		}
		return at, connect.NewError(connect.CodeFailedPrecondition, errors.New(msg))
	}

	if at.e != nil {
		at.prev = at.e.from
	} else {
		// Only l: the end of the last row before the gap, if any.
		for _, r := range rows {
			if r.to != nil && !r.to.After(b) && (at.prev == nil || r.to.After(*at.prev)) {
				at.prev, at.afterRow = r.to, true
			}
		}
	}
	if at.l != nil {
		at.next = at.l.to
	} else {
		// Only e: the start of the first row after the gap, if any.
		for _, r := range rows {
			if r.from != nil && r.from.After(b) && (at.next == nil || r.from.Before(*at.next)) {
				at.next = r.from
			}
		}
	}
	return at, nil
}

// interval is a legal interval [from, to); nil from is unbounded below and
// nil to is open.
type interval struct {
	from, to *time.Time
}

func (i interval) String() string {
	return "[" + describeStart(i.from) + ", " + describeEnd(i.to) + ")"
}

// startBefore reports whether start a comes before start b (nil: -∞).
func startBefore(a, b *time.Time) bool {
	switch {
	case a == nil:
		return b != nil
	case b == nil:
		return false
	}
	return a.Before(*b)
}

// uncovered returns the first part of [from, to) that no row covers, or nil
// when the rows cover all of it. rows must be in legal-time order and not
// overlap, as load returns them. It checks a parcel's references
// (docs/archive/parcel-writes/spec.md, References) and that its geometry lies inside
// its life (Geometry inside the parcel's life).
func uncovered(rows []legalRow, from, to *time.Time) *interval {
	// cursor is the start of the part not yet shown covered.
	cursor := from
	done := func() bool { return to != nil && cursor != nil && !cursor.Before(*to) }
	for _, r := range rows {
		if done() {
			return nil
		}
		if r.to != nil && !startBefore(cursor, r.to) {
			continue // r ends at or before cursor
		}
		if startBefore(cursor, r.from) {
			// A gap from cursor to r's start, or to `to` if that comes first.
			end := r.from
			if to != nil && !r.from.Before(*to) {
				end = to
			}
			return &interval{cursor, end}
		}
		if r.to == nil {
			return nil
		}
		cursor = r.to
	}
	if done() {
		return nil
	}
	return &interval{cursor, to}
}

// checkMoveTo refuses a move of the boundary at to that would empty a row
// or pass the boundary either side (prev and next in at).
func checkMoveTo(at boundaryAt, to time.Time) error {
	var passed *time.Time
	switch {
	case at.prev != nil && !to.After(*at.prev):
		passed = at.prev
	case at.next != nil && !to.Before(*at.next):
		passed = at.next
	default:
		return nil
	}
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
		"moving to %s would empty a row or pass the boundary at %s: remove that boundary first",
		describeStart(&to), describeStart(passed)))
}

// moveEffects says what moving boundary b to `to` does to the record's
// life: lost is the legal time no row covers any more (nil: none), and
// gainer is the row that covers time it didn't, gained (nil: none). A move
// of a boundary between two rows only shifts time between them.
func moveEffects(at boundaryAt, b, to time.Time) (lost *interval, gainer *legalRow, gained *interval) {
	switch {
	case at.e == nil && to.After(b): // a start moves later
		lost = &interval{&b, &to}
	case at.l == nil && to.Before(b): // an end moves earlier
		lost = &interval{&to, &b}
	}
	switch {
	case to.Before(b) && at.l != nil:
		gainer, gained = at.l, &interval{&to, &b}
	case to.After(b) && at.e != nil:
		gainer, gained = at.e, &interval{&b, &to}
	}
	return lost, gainer, gained
}

// moveBoundary moves the rows meeting at a boundary to `to`: the row that
// loses time first, so the rows never overlap. It returns the moved rows in
// legal-time order, with their new bounds.
func (tl timeline) moveBoundary(ctx context.Context, tx pgx.Tx, at boundaryAt, b, to time.Time, traceID string) ([]legalRow, error) {
	var moved []legalRow
	var e, l legalRow
	moveE := func() error { e = *at.e; e.to = &to; return tl.setRange(ctx, tx, e.id, e.from, e.to, traceID) }
	moveL := func() error { l = *at.l; l.from = &to; return tl.setRange(ctx, tx, l.id, l.from, l.to, traceID) }
	var steps []func() error
	switch {
	case at.e != nil && at.l != nil && to.Before(b):
		steps = []func() error{moveE, moveL}
	case at.e != nil && at.l != nil:
		steps = []func() error{moveL, moveE}
	case at.e != nil:
		steps = []func() error{moveE}
	default:
		steps = []func() error{moveL}
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return nil, err
		}
	}
	if at.e != nil {
		moved = append(moved, e)
	}
	if at.l != nil {
		moved = append(moved, l)
	}
	return moved, nil
}

// keepChoice is a Keep value of any service's enum.
type keepChoice int

const (
	keepUnspecified keepChoice = iota
	keepEarlier
	keepLater
)

// asKeep checks a Keep enum value's number, the same in every service.
func asKeep(n int32) (keepChoice, error) {
	if n < 0 || n > int32(keepLater) {
		return 0, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("keep %d is not a Keep value", n))
	}
	return keepChoice(n), nil
}

// removal is what removing a boundary does: kept spans [from, until), after
// dropped (nil unless two rows merge) is deleted. kept gains gained.
type removal struct {
	kept, dropped *legalRow
	from, until   *time.Time
	gained        interval
}

// planRemoval works out a boundary removal from what meets there.
// firstStart is the message refusing to remove the record's first start.
func planRemoval(at boundaryAt, b time.Time, keep keepChoice, firstStart string) (removal, error) {
	merging := at.e != nil && at.l != nil
	switch {
	case merging && keep == keepUnspecified:
		return removal{}, connect.NewError(connect.CodeInvalidArgument, errors.New(
			"two rows meet at the boundary: keep must say whose values span the merged range"))
	case !merging && keep != keepUnspecified:
		return removal{}, connect.NewError(connect.CodeInvalidArgument, errors.New(
			"only one row meets at the boundary: keep must be unspecified"))
	case at.e == nil && !at.afterRow:
		return removal{}, connect.NewError(connect.CodeFailedPrecondition, errors.New(firstStart))
	}
	var r removal
	switch {
	case merging && keep == keepEarlier:
		r = removal{kept: at.e, dropped: at.l, from: at.e.from, until: at.l.to, gained: interval{&b, at.l.to}}
	case merging:
		r = removal{kept: at.l, dropped: at.e, from: at.e.from, until: at.l.to, gained: interval{at.e.from, &b}}
	case at.e != nil:
		r = removal{kept: at.e, from: at.e.from, until: at.next, gained: interval{&b, at.next}}
	default:
		r = removal{kept: at.l, from: at.prev, until: at.l.to, gained: interval{at.prev, &b}}
	}
	return r, nil
}

// remove carries out a removal: the dropped row is deleted before the kept
// one extends, and the history trigger keeps both old versions. It returns
// the kept row with its new bounds.
func (tl timeline) remove(ctx context.Context, tx pgx.Tx, r removal, traceID string) (legalRow, error) {
	if r.dropped != nil {
		if _, err := tx.Exec(ctx, `DELETE FROM `+tl.table+` WHERE `+tl.rowID+` = $1`, r.dropped.id); err != nil {
			return legalRow{}, err
		}
	}
	kept := *r.kept
	kept.from, kept.to = r.from, r.until
	return kept, tl.setRange(ctx, tx, kept.id, kept.from, kept.to, traceID)
}
