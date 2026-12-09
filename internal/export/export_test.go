package export

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"reflect"
	"testing"
)

func TestSanitizeCSVCell(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "plain text", in: "hello world", want: "hello world"},
		{name: "URL with equals", in: "https://example.com/?a=1", want: "https://example.com/?a=1"},
		{name: "number", in: "42", want: "42"},
		{name: "equals", in: "=CMD|'/C calc'!A0", want: "'=CMD|'/C calc'!A0"},
		{name: "plus", in: "+1", want: "'+1"},
		{name: "minus", in: "-1", want: "'-1"},
		{name: "at", in: "@SUM(1+1)", want: "'@SUM(1+1)"},
		{name: "tab", in: "\t=1", want: "'\t=1"},
		{name: "tab text", in: "\tfoo", want: "'\tfoo"},
		{name: "carriage return", in: "\r=1", want: "'\r=1"},
		{name: "carriage return text", in: "\rfoo", want: "'\rfoo"},
		{name: "newline before equals", in: "\n=1", want: "'\n=1"},
		{name: "vertical tab before equals", in: "\v=1", want: "'\v=1"},
		{name: "form feed before equals", in: "\f=1", want: "'\f=1"},
		{name: "nbsp before equals", in: "\u00a0=1", want: "'\u00a0=1"},
		{name: "em space before plus", in: "\u2003+1", want: "'\u2003+1"},
		{name: "nul control before minus", in: "\x00-1", want: "'\x00-1"},
		{name: "mixed unicode space and control before at", in: " \n\v\f\u00a0@SUM(1)", want: "' \n\v\f\u00a0@SUM(1)"},
		{name: "leading spaces before equals", in: " =1", want: "' =1"},
		{name: "leading space before tab text", in: " \tfoo", want: "' \tfoo"},
		{name: "multiple spaces before tab", in: "   \t=1", want: "'   \t=1"},
		{name: "multiple spaces before plus", in: "  +1+2", want: "'  +1+2"},
		{name: "spaces only", in: "   ", want: "   "},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := SanitizeCSVCell(tc.in); got != tc.want {
				t.Fatalf("SanitizeCSVCell(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestWriteZIPAndEncodeZIPBase64(t *testing.T) {
	t.Parallel()

	tables := []Table{
		{
			Filename: "pages.csv",
			Headers:  []string{"path", "visitors"},
			Rows: [][]string{
				{"/home", "100"},
				{"=CMD|'/C calc'!A0", "5"},
				{" =1+1", "2"},
			},
		},
		{
			Filename: "referrers.csv",
			Headers:  []string{"domain", "=header"},
			Rows: [][]string{
				{"+evil.com", "10"},
				{"-1", "1"},
				{"@SUM(A1)", "3"},
				{"\t=1", "4"},
				{"\r=1", "5"},
				{"\n=1", "6"},
				{"\v=1", "7"},
				{"\f=1", "8"},
				{"\u00a0=1", "9"},
				{"\u2003+1", "10"},
				{"\x00-1", "11"},
				{" \n\v\f\u00a0@SUM(1)", "12"},
			},
		},
	}

	var buf bytes.Buffer
	if err := WriteZIP(&buf, tables); err != nil {
		t.Fatalf("WriteZIP error: %v", err)
	}

	encoded, err := EncodeZIPBase64(tables)
	if err != nil {
		t.Fatalf("EncodeZIPBase64 error: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("base64 decode error: %v", err)
	}
	if !bytes.Equal(buf.Bytes(), decoded) {
		t.Fatalf("EncodeZIPBase64 bytes differ from WriteZIP bytes")
	}

	zr, err := zip.NewReader(bytes.NewReader(decoded), int64(len(decoded)))
	if err != nil {
		t.Fatalf("zip.NewReader error: %v", err)
	}
	if len(zr.File) != 2 {
		t.Fatalf("zip entry count = %d, want 2", len(zr.File))
	}

	wantCSV := map[string][][]string{
		"pages.csv": {
			{"path", "visitors"},
			{"/home", "100"},
			{"'=CMD|'/C calc'!A0", "5"},
			{"' =1+1", "2"},
		},
		"referrers.csv": {
			{"domain", "'=header"},
			{"'+evil.com", "10"},
			{"'-1", "1"},
			{"'@SUM(A1)", "3"},
			{"'\t=1", "4"},
			{"'\r=1", "5"},
			{"'\n=1", "6"},
			{"'\v=1", "7"},
			{"'\f=1", "8"},
			{"'\u00a0=1", "9"},
			{"'\u2003+1", "10"},
			{"'\x00-1", "11"},
			{"' \n\v\f\u00a0@SUM(1)", "12"},
		},
	}

	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %q: %v", f.Name, err)
		}
		records, err := csv.NewReader(rc).ReadAll()
		rc.Close()
		if err != nil {
			t.Fatalf("read csv %q: %v", f.Name, err)
		}
		want, ok := wantCSV[f.Name]
		if !ok {
			t.Fatalf("unexpected zip entry %q", f.Name)
		}
		if !reflect.DeepEqual(records, want) {
			t.Fatalf("csv %q = %#v, want %#v", f.Name, records, want)
		}
	}
}

func TestWriteZIPEmptyAndValidation(t *testing.T) {
	t.Parallel()

	t.Run("empty tables writes valid empty zip", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		if err := WriteZIP(&buf, nil); err != nil {
			t.Fatalf("WriteZIP(nil) error: %v", err)
		}
		zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatalf("zip.NewReader error: %v", err)
		}
		if len(zr.File) != 0 {
			t.Fatalf("expected 0 zip entries, got %d", len(zr.File))
		}
	})

	invalidNames := []string{
		"",
		".",
		"..",
		"../secret.csv",
		"sub/file.csv",
		`sub\file.csv`,
		"bad\x00.csv",
	}
	for _, name := range invalidNames {
		t.Run("rejects invalid filename", func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			if err := WriteZIP(&buf, []Table{{Filename: name}}); err == nil {
				t.Fatalf("expected error for invalid filename %q", name)
			}
			if _, err := EncodeZIPBase64([]Table{{Filename: name}}); err == nil {
				t.Fatalf("EncodeZIPBase64 expected error for invalid filename %q", name)
			}
		})
	}

	t.Run("rejects duplicate filenames", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		err := WriteZIP(&buf, []Table{
			{Filename: "pages.csv"},
			{Filename: "pages.csv"},
		})
		if err == nil {
			t.Fatal("expected error for duplicate filename")
		}
	})
}
