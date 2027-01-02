package modelingruns

import (
	"fmt"
	"strings"
)

const (
	// maxProblems is how many problems are listed. After them, one last entry
	// says how many were left out.
	maxProblems = 100
	// maxExamples is how many example IDs a problem gives.
	maxExamples = 5
)

// Problem is one thing wrong with an uploaded run.
type Problem struct {
	// Field is the file, file.column, or the manifest key's path, such as
	// manifest.model_groups[2].ensemble. It's empty for the entry that says how
	// many problems were left out.
	Field string
	// Message says what's wrong.
	Message string
	// Rows is how many rows have the problem, or 0 if it isn't about rows.
	Rows int64
	// Examples holds the IDs of up to 5 of those rows.
	Examples []string
}

// String is the problem without its field.
func (p Problem) String() string {
	if p.Rows == 0 {
		return p.Message
	}
	s := fmt.Sprintf("%s (%d row", p.Message, p.Rows)
	if p.Rows > 1 {
		s += "s"
	}
	if len(p.Examples) > 0 {
		s += ": " + strings.Join(p.Examples, ", ")
		if p.Rows > int64(len(p.Examples)) {
			s += ", ..."
		}
	}
	return s + ")"
}

// problems collects what's wrong with a run.
type problems struct {
	list    []*Problem
	leftOut int
}

// add records a problem that isn't about rows.
func (p *problems) add(field, format string, args ...any) {
	p.insert(&Problem{Field: field, Message: fmt.Sprintf(format, args...)})
}

func (p *problems) insert(x *Problem) {
	if len(p.list) == maxProblems {
		p.leftOut++
		return
	}
	p.list = append(p.list, x)
}

// all returns what was collected, or nil.
func (p *problems) all() []Problem {
	var out []Problem
	for _, x := range p.list {
		out = append(out, *x)
	}
	if p.leftOut > 0 {
		out = append(out, Problem{Message: fmt.Sprintf("%d more problems aren't listed", p.leftOut)})
	}
	return out
}

// tally counts the rows with one problem. It's recorded once it has a row.
type tally struct {
	p *problems
	x Problem
}

func (p *problems) tally(field, format string, args ...any) *tally {
	return &tally{p: p, x: Problem{Field: field, Message: fmt.Sprintf(format, args...)}}
}

// row counts a row. example is called only if its ID is needed.
func (t *tally) row(example func() string) {
	if t.x.Rows == 0 {
		t.p.insert(&t.x)
	}
	t.x.Rows++
	if len(t.x.Examples) < maxExamples {
		t.x.Examples = append(t.x.Examples, example())
	}
}
