package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
)

func TestResolveModelingDatasetRequest(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 123_456_789, time.UTC)
	stored := now.Truncate(time.Microsecond)
	since := timestamppb.New(time.Date(2021, 1, 1, 0, 0, 0, 999, time.UTC))
	const a, b = "aaaaaaaa-0000-4000-8000-000000000001", "aaaaaaaa-0000-4000-8000-000000000002"

	got, err := resolveModelingDatasetRequest(&modelingv1.CreateModelingDatasetRequest{
		SalesSince: since, TransferCodeIds: []string{b, a, strings.ToUpper(b)},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !got.GetLegalAsOf().AsTime().Equal(stored) {
		t.Errorf("legal_as_of defaults to %v, want the request's time %v", got.GetLegalAsOf().AsTime(), stored)
	}
	if want := since.AsTime().Truncate(time.Microsecond); !got.GetSalesSince().AsTime().Equal(want) {
		t.Errorf("sales_since = %v, want %v", got.GetSalesSince().AsTime(), want)
	}
	if !slices.Equal(got.GetTransferCodeIds(), []string{b, a}) || got.ValuationId != nil {
		t.Errorf("codes %v, valuation %v; want each code once, in order, and none", got.GetTransferCodeIds(), got.ValuationId)
	}

	// The window may be a single instant.
	if _, err := resolveModelingDatasetRequest(&modelingv1.CreateModelingDatasetRequest{LegalAsOf: since, SalesSince: since}, now); err != nil {
		t.Errorf("sales_since equal to legal_as_of: %v", err)
	}

	bad := "nope"
	for name, tc := range map[string]struct {
		req  *modelingv1.CreateModelingDatasetRequest
		want string
	}{
		"no sales_since":      {&modelingv1.CreateModelingDatasetRequest{}, "sales_since"},
		"invalid sales_since": {&modelingv1.CreateModelingDatasetRequest{SalesSince: &timestamppb.Timestamp{Nanos: -1}}, "sales_since"},
		"invalid legal_as_of": {&modelingv1.CreateModelingDatasetRequest{SalesSince: since, LegalAsOf: &timestamppb.Timestamp{Nanos: -1}}, "legal_as_of"},
		"since after as of":   {&modelingv1.CreateModelingDatasetRequest{SalesSince: timestamppb.New(now), LegalAsOf: since}, "sales_since"},
		"since after now":     {&modelingv1.CreateModelingDatasetRequest{SalesSince: timestamppb.New(now.Add(time.Hour))}, "sales_since"},
		"malformed code":      {&modelingv1.CreateModelingDatasetRequest{SalesSince: since, TransferCodeIds: []string{a, bad}}, "transfer_code_ids"},
		"malformed valuation": {&modelingv1.CreateModelingDatasetRequest{SalesSince: since, ValuationId: &bad}, "valuation_id"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := resolveModelingDatasetRequest(tc.req, now)
			if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want InvalidArgument naming %s", err, tc.want)
			}
		})
	}
}
