package objectstore

import (
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
)

var testUploadID = uuid.MustParse("0b7c3c1e-6d6a-4f7e-9c41-6a1f0e2d3c4b")

func TestPendingKey(t *testing.T) {
	if got, want := pendingKey(testPurpose(), testUploadID), "pending/assessment/roll-uploads/0b7c3c1e-6d6a-4f7e-9c41-6a1f0e2d3c4b"; got != want {
		t.Errorf("pendingKey = %q, want %q", got, want)
	}
}

func TestRecordedKey(t *testing.T) {
	const roll = "5f0c1b2a-3d4e-4f60-8a1b-2c3d4e5f6a7b"
	cases := []struct {
		path, ext, want string
	}{
		{roll, "parquet", "assessment/roll-uploads/" + roll + "/0b7c3c1e-6d6a-4f7e-9c41-6a1f0e2d3c4b.parquet"},
		{roll + "/attachments", "", "assessment/roll-uploads/" + roll + "/attachments/0b7c3c1e-6d6a-4f7e-9c41-6a1f0e2d3c4b"},
		{"", "csv", "assessment/roll-uploads/0b7c3c1e-6d6a-4f7e-9c41-6a1f0e2d3c4b.csv"},
		{"v1.2_final-A", "", "assessment/roll-uploads/v1.2_final-A/0b7c3c1e-6d6a-4f7e-9c41-6a1f0e2d3c4b"},
	}
	for _, tc := range cases {
		got, err := recordedKey(testPurpose(), tc.path, testUploadID, tc.ext)
		if err != nil {
			t.Errorf("recordedKey(%q, %q): %v", tc.path, tc.ext, err)
			continue
		}
		if got != tc.want {
			t.Errorf("recordedKey(%q, %q) = %q, want %q", tc.path, tc.ext, got, tc.want)
		}
		if !strings.HasSuffix(strings.TrimSuffix(got, "."+tc.ext), testUploadID.String()) {
			t.Errorf("key %q doesn't end with its upload ID", got)
		}
	}
}

func TestRecordedKeyRefusesEscapes(t *testing.T) {
	for _, path := range []string{
		"..", "../other", "a/../../b", "./a", "a/./b",
		"/a", "a/", "a//b", "/",
		"a b", "a\\b", "a?b", "a%2fb", "ä",
	} {
		if _, err := recordedKey(testPurpose(), path, testUploadID, ""); err == nil {
			t.Errorf("feature path %q accepted", path)
		} else if CodeOf(err) != connect.CodeInternal {
			t.Errorf("feature path %q: code %v, want Internal", path, CodeOf(err))
		}
	}
	for _, ext := range []string{".parquet", "PARQUET", "tar.gz", "a-b", "a/b"} {
		if _, err := recordedKey(testPurpose(), "", testUploadID, ext); err == nil {
			t.Errorf("extension %q accepted", ext)
		}
	}
}

func TestOwnsKey(t *testing.T) {
	p := testPurpose()
	other := testPurpose()
	other.Name = "roll-uploads-old"
	key, err := recordedKey(p, "x", testUploadID, "")
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]bool{
		pendingKey(p, testUploadID):     true,
		key:                             true,
		pendingKey(other, testUploadID): false,
		"assessment/roll-uploads-old/x": false,
		"instance-metadata.json":        false,
		"pending/assessment/other/x":    false,
	}
	for k, want := range cases {
		if got := ownsKey(p, k); got != want {
			t.Errorf("ownsKey(%q) = %v, want %v", k, got, want)
		}
	}
}
