package datasetexport

import (
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Request is what a dataset holds (docs/archive/modeling-datasets/spec.md, What a
// dataset holds). The caller has checked it.
type Request struct {
	DatasetID  uuid.UUID
	LegalAsOf  time.Time
	SalesSince time.Time
	// TransferCodeIDs keeps only transfers with at least one of these codes.
	// Empty keeps every transfer.
	TransferCodeIDs []uuid.UUID
	// ValuationID names the valuation whose values to include, if any.
	ValuationID *uuid.UUID
}

// File is one stored file.
type File struct {
	Name   string
	Format Format
	// RowCount is nil for the manifest.
	RowCount  *int64
	SizeBytes int64
	SHA256    []byte

	columns []column
}

// Dataset is a finished export.
type Dataset struct {
	// ReadAt is the snapshot's system time.
	ReadAt time.Time
	// Files are in the order written, the manifest last.
	Files []File
}

type manifest struct {
	SchemaVersion   string             `json:"schema_version"`
	DatasetID       uuid.UUID          `json:"dataset_id"`
	LegalAsOf       time.Time          `json:"legal_as_of"`
	ReadAt          time.Time          `json:"read_at"`
	SalesSince      time.Time          `json:"sales_since"`
	TransferCodeIDs []uuid.UUID        `json:"transfer_code_ids"`
	Valuation       *manifestValuation `json:"valuation"`
	Files           []manifestFile     `json:"files"`
}

type manifestValuation struct {
	ID            uuid.UUID `json:"id"`
	ValuationDate time.Time `json:"valuation_date"`
}

type manifestFile struct {
	Name      string           `json:"name"`
	Format    Format           `json:"format"`
	RowCount  *int64           `json:"row_count"`
	SizeBytes int64            `json:"size_bytes"`
	SHA256    string           `json:"sha256"`
	Columns   []manifestColumn `json:"columns"`
}

type manifestColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
}

// encodeManifest returns the manifest of the files. valuationDate is that of
// the request's valuation, if it names one.
func encodeManifest(req Request, readAt, valuationDate time.Time, files []File) ([]byte, error) {
	m := manifest{
		SchemaVersion:   SchemaVersion,
		DatasetID:       req.DatasetID,
		LegalAsOf:       req.LegalAsOf.UTC(),
		ReadAt:          readAt.UTC(),
		SalesSince:      req.SalesSince.UTC(),
		TransferCodeIDs: append([]uuid.UUID{}, req.TransferCodeIDs...), // [], never null
		Files:           make([]manifestFile, len(files)),
	}
	if req.ValuationID != nil {
		m.Valuation = &manifestValuation{ID: *req.ValuationID, ValuationDate: valuationDate.UTC()}
	}
	for i, f := range files {
		mf := manifestFile{
			Name: f.Name, Format: f.Format, RowCount: f.RowCount, SizeBytes: f.SizeBytes,
			SHA256: hex.EncodeToString(f.SHA256), Columns: make([]manifestColumn, len(f.columns)),
		}
		for j, c := range f.columns {
			mf.Columns[j] = manifestColumn{Name: c.name, Type: c.typ.String(), Nullable: c.nullable}
		}
		m.Files[i] = mf
	}
	return json.MarshalIndent(m, "", "  ")
}
