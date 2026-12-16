package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func noop(context.Context, *Job) (proto.Message, error) { return nil, nil }

func TestRegister(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(Kind{Module: "testmod", Name: "echo", Run: noop}); err != nil {
		t.Fatal(err)
	}
	k, ok := r.Kind("testmod.echo")
	if !ok {
		t.Fatal("testmod.echo not registered")
	}
	if k.MaxAttempts != DefaultMaxAttempts || k.Timeout != DefaultTimeout {
		t.Errorf("defaults: MaxAttempts %d, Timeout %v; want %d, %v", k.MaxAttempts, k.Timeout, DefaultMaxAttempts, DefaultTimeout)
	}
	if err := r.Register(Kind{Module: "testmod", Name: "echo", Run: noop}); err == nil ||
		!strings.Contains(err.Error(), "already registered") {
		t.Errorf("duplicate: got %v; want already registered", err)
	}

	refused := map[string]Kind{
		"upper-case module":     {Module: "TestMod", Name: "x", Run: noop},
		"digit first":           {Module: "testmod", Name: "1x", Run: noop},
		"dot in name":           {Module: "testmod", Name: "a.b", Run: noop},
		"empty name":            {Module: "testmod", Run: noop},
		"no Run":                {Module: "testmod", Name: "x"},
		"negative attempts":     {Module: "testmod", Name: "x", Run: noop, MaxAttempts: -1},
		"negative timeout":      {Module: "testmod", Name: "x", Run: noop, Timeout: -time.Second},
		"negative interval":     {Module: "testmod", Name: "x", Run: noop, Interval: -time.Second},
		"periodic with request": {Module: "testmod", Name: "x", Run: noop, Interval: time.Hour, Request: &emptypb.Empty{}},
	}
	for name, k := range refused {
		if err := r.Register(k); err == nil {
			t.Errorf("%s: registered; want an error", name)
		}
	}

	if err := r.Register(Kind{Module: "other", Name: "tick", Run: noop, Interval: time.Minute}); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(r.Modules()); got != "[other testmod]" {
		t.Errorf("Modules() = %s; want [other testmod]", got)
	}
	if k, _ := r.Kind("other.tick"); !k.Periodic() {
		t.Error("other.tick isn't periodic")
	}
}

func TestClassify(t *testing.T) {
	bad := connect.NewError(connect.CodeInvalidArgument, errors.New("row 3 is invalid"))
	detail, err := connect.NewErrorDetail(&errdetails.BadRequest{
		FieldViolations: []*errdetails.BadRequest_FieldViolation{{Field: "rows[3]", Description: "invalid"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	bad.AddDetail(detail)

	cases := []struct {
		name      string
		err       error
		code      connect.Code
		message   string
		permanent bool
		hidden    bool
	}{
		{"invalid argument", bad, connect.CodeInvalidArgument, "row 3 is invalid", true, false},
		{"wrapped not found", fmt.Errorf("loading: %w", connect.NewError(connect.CodeNotFound, errors.New("gone"))), connect.CodeNotFound, "gone", true, false},
		{"unavailable", connect.NewError(connect.CodeUnavailable, errors.New("busy")), connect.CodeUnavailable, "busy", false, false},
		{"plain error", errors.New(`relation "core.secret" does not exist`), connect.CodeInternal, "job failed", false, true},
		{"permanent plain error", Permanent(errors.New("no")), connect.CodeInternal, "job failed", true, true},
		{"permanent unavailable", Permanent(connect.NewError(connect.CodeUnavailable, errors.New("busy"))), connect.CodeUnavailable, "busy", true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := classify(c.err)
			if connect.Code(o.status.GetCode()) != c.code || o.status.GetMessage() != c.message ||
				o.permanent != c.permanent || o.hidden != c.hidden {
				t.Errorf("got code %v %q, permanent %v, hidden %v; want %v %q, %v, %v",
					connect.Code(o.status.GetCode()), o.status.GetMessage(), o.permanent, o.hidden,
					c.code, c.message, c.permanent, c.hidden)
			}
		})
	}

	// Details survive, and decode as what went in.
	o := classify(bad)
	if len(o.status.Details) != 1 {
		t.Fatalf("%d details; want 1", len(o.status.Details))
	}
	var br errdetails.BadRequest
	if err := o.status.Details[0].UnmarshalTo(&br); err != nil || br.FieldViolations[0].Field != "rows[3]" {
		t.Errorf("detail: %v, %v", &br, err)
	}
	if Permanent(nil) != nil {
		t.Error("Permanent(nil) isn't nil")
	}
}

func TestBackoff(t *testing.T) {
	want := map[int]time.Duration{
		1: 10 * time.Second, 2: 20 * time.Second, 3: 40 * time.Second,
		6: 320 * time.Second, 7: 10 * time.Minute, 50: 10 * time.Minute,
	}
	for attempt, d := range want {
		if got := backoff(attempt, DefaultTimings().BackoffBase, DefaultTimings().BackoffMax); got != d {
			t.Errorf("backoff(%d) = %v; want %v", attempt, got, d)
		}
	}
}
