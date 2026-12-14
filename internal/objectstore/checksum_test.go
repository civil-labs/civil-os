package objectstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
)

func TestChooseChecksum(t *testing.T) {
	sum := sha256.Sum256([]byte("synthetic"))
	good := hex.EncodeToString(sum[:])

	got, err := chooseChecksum(testPurpose(), []DeclaredChecksum{{SHA256, good}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Algorithm != SHA256 || !bytes.Equal(got.Value, sum[:]) || got.Hex() != good {
		t.Errorf("chooseChecksum = %+v", got)
	}

	invalid := []struct {
		name     string
		declared []DeclaredChecksum
		want     string
	}{
		{"none", nil, "at least one"},
		{"unspecified", []DeclaredChecksum{{"", good}}, "unspecified"},
		{"unknown", []DeclaredChecksum{{"crc64nvme", "00"}, {SHA256, good}}, "unknown checksum algorithm"},
		{"repeated", []DeclaredChecksum{{SHA256, good}, {SHA256, good}}, "given twice"},
		{"upper-case hex", []DeclaredChecksum{{SHA256, strings.ToUpper(good)}}, "lower-case hex"},
		{"short", []DeclaredChecksum{{SHA256, good[:62]}}, "64 hex digits"},
		{"long", []DeclaredChecksum{{SHA256, good + "00"}}, "64 hex digits"},
		{"not hex", []DeclaredChecksum{{SHA256, strings.Repeat("g", 64)}}, "lower-case hex"},
		{"base64", []DeclaredChecksum{{SHA256, "n5NS2ZbBwzv5jsYS1QiVfb5Gq8uJyRTkKFx9U56jGbk="}}, "64 hex digits"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := chooseChecksum(testPurpose(), tc.declared)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one containing %q", err, tc.want)
			}
			if CodeOf(err) != connect.CodeInvalidArgument {
				t.Errorf("code = %v, want InvalidArgument", CodeOf(err))
			}
		})
	}
}

// TestChooseChecksumPreference uses a second algorithm that exists only in
// the test, to check the purpose's order decides and that a request with
// none accepted lists the accepted ones.
func TestChooseChecksumPreference(t *testing.T) {
	const fake Algorithm = "test-fake"
	restore := registerTestAlgorithm(fake, 4)
	defer restore()

	sum := sha256.Sum256([]byte("synthetic"))
	sha := DeclaredChecksum{SHA256, hex.EncodeToString(sum[:])}
	fk := DeclaredChecksum{fake, "0a0b0c0d"}

	p := testPurpose()
	p.Checksums = []Algorithm{fake, SHA256}
	got, err := chooseChecksum(p, []DeclaredChecksum{sha, fk})
	if err != nil || got.Algorithm != fake {
		t.Errorf("most preferred: got %v, %v; want %s", got.Algorithm, err, fake)
	}
	p.Checksums = []Algorithm{SHA256, fake}
	got, err = chooseChecksum(p, []DeclaredChecksum{fk, sha})
	if err != nil || got.Algorithm != SHA256 {
		t.Errorf("most preferred: got %v, %v; want sha256", got.Algorithm, err)
	}

	// A known algorithm the purpose doesn't accept is ignored, and with
	// nothing else the error lists the accepted ones in order.
	p.Checksums = []Algorithm{SHA256}
	_, err = chooseChecksum(p, []DeclaredChecksum{fk})
	var unsupported *UnsupportedChecksumError
	if !errors.As(err, &unsupported) {
		t.Fatalf("error = %v, want *UnsupportedChecksumError", err)
	}
	if !slices.Equal(unsupported.Accepted, []Algorithm{SHA256}) {
		t.Errorf("accepted = %v", unsupported.Accepted)
	}
	if CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("code = %v, want InvalidArgument", CodeOf(err))
	}
}

func TestAlgorithmHash(t *testing.T) {
	h := SHA256.newHash()
	h.Write([]byte("synthetic"))
	want := sha256.Sum256([]byte("synthetic"))
	if !bytes.Equal(h.Sum(nil), want[:]) {
		t.Error("SHA256.newHash doesn't compute SHA-256")
	}
}

// registerTestAlgorithm adds an algorithm with a digest of size bytes, for
// tests only, and returns a function that removes it.
func registerTestAlgorithm(a Algorithm, size int) func() {
	algorithms[a] = algorithmSpec{size, sha256.New}
	return func() { delete(algorithms, a) }
}
