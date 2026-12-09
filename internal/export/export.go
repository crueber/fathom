// Package export provides safe CSV and ZIP archive serialization for analytics exports.
package export

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode"
)

// Table represents a single CSV file to include in an exported ZIP archive.
type Table struct {
	Filename string
	Headers  []string
	Rows     [][]string
}

// SanitizeCSVCell neutralizes spreadsheet formula injection by prefixing cells
// whose raw value (or value after leading whitespace/control characters) starts
// with '=', '+', '-', '@', '\t', or '\r' with a single quote.
func SanitizeCSVCell(s string) string {
	for _, r := range s {
		if isFormulaPrefixRune(r) {
			return "'" + s
		}
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			continue
		}
		return s
	}
	return s
}

func isFormulaPrefixRune(r rune) bool {
	switch r {
	case '=', '+', '-', '@', '\t', '\r':
		return true
	default:
		return false
	}
}

// WriteZIP writes each table as a sanitized CSV file into a ZIP archive written to w.
func WriteZIP(w io.Writer, tables []Table) error {
	zw := zip.NewWriter(w)
	seen := make(map[string]struct{}, len(tables))

	for _, table := range tables {
		if err := validateFilename(table.Filename); err != nil {
			return err
		}
		if _, exists := seen[table.Filename]; exists {
			return fmt.Errorf("duplicate export filename %q", table.Filename)
		}
		seen[table.Filename] = struct{}{}

		fw, err := zw.Create(table.Filename)
		if err != nil {
			return fmt.Errorf("create zip entry %q: %w", table.Filename, err)
		}

		cw := csv.NewWriter(fw)
		if len(table.Headers) > 0 {
			if err := cw.Write(sanitizeRow(table.Headers)); err != nil {
				return fmt.Errorf("write headers for %q: %w", table.Filename, err)
			}
		}
		for _, row := range table.Rows {
			if err := cw.Write(sanitizeRow(row)); err != nil {
				return fmt.Errorf("write row for %q: %w", table.Filename, err)
			}
		}
		cw.Flush()
		if err := cw.Error(); err != nil {
			return fmt.Errorf("flush csv for %q: %w", table.Filename, err)
		}
	}

	if err := zw.Close(); err != nil {
		return fmt.Errorf("close zip archive: %w", err)
	}
	return nil
}

// EncodeZIPBase64 serializes tables into a ZIP archive and returns its standard base64 encoding.
func EncodeZIPBase64(tables []Table) (string, error) {
	var buf bytes.Buffer
	if err := WriteZIP(&buf, tables); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func sanitizeRow(row []string) []string {
	out := make([]string, len(row))
	for i, cell := range row {
		out[i] = SanitizeCSVCell(cell)
	}
	return out
}

func validateFilename(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("invalid export filename %q", name)
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("export filename must be a clean basename: %q", name)
	}
	if path.Clean(name) != name || path.Base(name) != name {
		return fmt.Errorf("export filename must be a clean basename: %q", name)
	}
	return nil
}
