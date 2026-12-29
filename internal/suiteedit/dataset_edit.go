package suiteedit

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"gorequest/internal/core"
	"gorequest/internal/runner"
)

// ErrDatasetEdit deliberately excludes raw cell values and parser errors.
var ErrDatasetEdit = errors.New("cannot edit this dataset: check the file, limits and value types")

// DatasetEdit owns a complete, bounded snapshot, independent of DatasetPreview.
// Only existing cell values can change. Offsets refer to the original bytes.
type DatasetEdit struct {
	store    *core.Store
	spec     *runner.DatasetSpec
	raw      []byte
	baseline string
	rows     [][]datasetCell
}

type datasetCell struct {
	field, kind, original, value string
	start, end                   int
}

// Rows returns the number of complete data rows, excluding the CSV header.
func (e *DatasetEdit) Rows() int { return len(e.rows) }

// Columns returns the number of fields per row.
func (e *DatasetEdit) Columns() int {
	if len(e.rows) == 0 {
		return 0
	}
	return len(e.rows[0])
}

// Cell returns the column name, scalar type and editable value at zero-based
// coordinates. Callers must mask sensitive fields before displaying a value.
func (e *DatasetEdit) Cell(row, col int) (field, kind string, value *string) {
	if row < 0 || row >= len(e.rows) || col < 0 || col >= len(e.rows[row]) {
		return "", "", nil
	}
	c := &e.rows[row][col]
	return c.field, c.kind, &c.value
}

// Dirty reports changes to data only, independently of the suite configuration.
func (e *DatasetEdit) Dirty() bool {
	for _, row := range e.rows {
		for _, c := range row {
			if c.value != c.original {
				return true
			}
		}
	}
	return false
}

func (e *DatasetEdit) fingerprint() string {
	var b strings.Builder
	b.WriteString(e.baseline)
	for _, row := range e.rows {
		for _, c := range row {
			if c.value != c.original {
				fmt.Fprintf(&b, "/%d/%d/%s", c.start, len(c.value), c.value)
			}
		}
	}
	return core.Digest([]byte(b.String()))
}

func editLimit(spec *runner.DatasetSpec) int64 {
	if spec.MaxBytes > 0 {
		return min(spec.MaxBytes, runner.DefaultPreviewBytes)
	}
	return runner.DefaultPreviewBytes
}

func readEditFile(store *core.Store, spec *runner.DatasetSpec) ([]byte, string, error) {
	rel, err := core.ValidateProjectRelPath(spec.File)
	if err != nil || !strings.EqualFold(filepath.Ext(rel), "."+spec.Format) {
		return nil, "", ErrDatasetEdit
	}
	if _, err := store.ResolvePath(rel); err != nil {
		return nil, "", ErrDatasetEdit
	}
	// Reject links even within the project: an atomic replacement would
	// replace the link itself. Check regularity before opening a possible FIFO.
	path := store.Root
	for _, part := range strings.Split(rel, "/") {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if err != nil {
			return nil, "", err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() && !info.Mode().IsRegular() {
			return nil, "", ErrDatasetEdit
		}
	}
	return store.ReadBounded(rel, editLimit(spec))
}

// BeginDatasetEdit reads the full file, never a preview prefix. Runner checks
// the original shape, projection and type rules. These remain fixed while editing.
func (d *Draft) BeginDatasetEdit(p *core.Project) error {
	if d == nil || d.DataEdit != nil || !d.Dataset.Enabled || p == nil || p.Store == nil {
		return ErrDatasetEdit
	}
	spec := d.Dataset.Spec()
	if spec.Format != "csv" && spec.Format != "json" || spec.MaxRows < 0 || spec.MaxBytes < 0 {
		return ErrDatasetEdit
	}
	raw, digest, err := readEditFile(p.Store, spec)
	if err != nil {
		return ErrDatasetEdit
	}
	rows, err := parseEditRows(raw, spec)
	if err != nil || runner.ValidateDataset(p, spec) != nil {
		return ErrDatasetEdit
	}
	// The runner validates through its own Store read. Reject a change
	// between the bounded snapshot and validation.
	if _, current, err := readEditFile(p.Store, spec); err != nil || current != digest {
		return ErrDatasetEdit
	}
	d.DataEdit = &DatasetEdit{store: p.Store, spec: spec, raw: raw, baseline: digest, rows: rows}
	return nil
}

func parseEditRows(raw []byte, spec *runner.DatasetSpec) ([][]datasetCell, error) {
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 || int64(len(raw)) > editLimit(spec) {
		return nil, ErrDatasetEdit
	}
	limit := runner.DefaultMaxRows
	if spec.MaxRows > 0 {
		limit = min(limit, spec.MaxRows)
	}
	if spec.Format == "csv" {
		return csvEditRows(raw, spec.Delimiter, limit)
	}
	return jsonEditRows(raw, limit)
}

func csvEditRows(raw []byte, delim string, limit int) ([][]datasetCell, error) {
	body := bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	reader := csv.NewReader(bytes.NewReader(body))
	if delim == "" {
		delim = ","
	}
	if utf8.RuneCountInString(delim) != 1 {
		return nil, ErrDatasetEdit
	}
	reader.Comma, _ = utf8.DecodeRuneInString(delim)
	header, err := reader.Read()
	if err != nil || len(header) > runner.DefaultMaxColumns {
		return nil, ErrDatasetEdit
	}
	// FieldPos counts byte columns within physical lines, including quoted
	// multiline fields. InputOffset points past the record's original newline.
	lines := []int{len(raw) - len(body)}
	for i, b := range raw {
		if b == '\n' {
			lines = append(lines, i+1)
		}
	}
	var rows [][]datasetCell
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(rows) >= limit {
			return nil, ErrDatasetEdit
		}
		end := lines[0] + int(reader.InputOffset())
		if raw[end-1] == '\n' {
			end--
			if end > 0 && raw[end-1] == '\r' {
				end--
			}
		}
		row := make([]datasetCell, len(record))
		for i := len(record) - 1; i >= 0; i-- {
			line, col := reader.FieldPos(i)
			start := lines[line-1] + col - 1
			if start > end {
				return nil, ErrDatasetEdit
			}
			row[i] = datasetCell{strings.TrimSpace(header[i]), "string", record[i], record[i], start, end}
			end = start - len(delim)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, ErrDatasetEdit
	}
	return rows, nil
}

func jsonEditRows(raw []byte, limit int) ([][]datasetCell, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	take := func(want json.Delim) bool {
		t, err := dec.Token()
		return err == nil && t == want
	}
	if !take('[') {
		return nil, ErrDatasetEdit
	}
	var rows [][]datasetCell
	for dec.More() {
		if len(rows) >= limit || !take('{') {
			return nil, ErrDatasetEdit
		}
		seen := map[string]bool{}
		var row []datasetCell
		for dec.More() {
			key, err := dec.Token()
			field, ok := key.(string)
			if err != nil || !ok || seen[field] || len(row) >= runner.DefaultMaxColumns {
				return nil, ErrDatasetEdit
			}
			seen[field] = true
			start := int(dec.InputOffset())
			tok, err := dec.Token()
			if err != nil {
				return nil, ErrDatasetEdit
			}
			end := int(dec.InputOffset())
			for start < end && strings.IndexByte(": \t\r\n", raw[start]) >= 0 {
				start++
			}
			c := datasetCell{field: field, start: start, end: end}
			switch v := tok.(type) {
			case string:
				c.kind, c.value = "string", v
			case json.Number:
				c.kind, c.value = "number", v.String()
			case bool:
				c.kind, c.value = "boolean", strconv.FormatBool(v)
			case nil:
				c.kind, c.value = "null", "null"
			default:
				return nil, ErrDatasetEdit
			}
			c.original = c.value
			row = append(row, c)
		}
		if !take('}') || len(row) == 0 || len(rows) > 0 && len(row) != len(rows[0]) {
			return nil, ErrDatasetEdit
		}
		rows = append(rows, row)
	}
	if !take(']') || len(rows) == 0 {
		return nil, ErrDatasetEdit
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ErrDatasetEdit
	}
	return rows, nil
}

// Check changed values against the runner's conversion rules. Shape, headers
// and field selection are immutable, so no temporary plaintext file is needed.
func (e *DatasetEdit) encode(c datasetCell) (string, error) {
	v := c.value
	if len(v) > int(editLimit(e.spec)) || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
		return "", ErrDatasetEdit
	}
	switch e.spec.Types[c.field] {
	case "boolean":
		if b := strings.ToLower(strings.TrimSpace(v)); b != "true" && b != "false" {
			return "", ErrDatasetEdit
		}
	case "number":
		n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return "", ErrDatasetEdit
		}
	}
	if e.spec.Format == "csv" {
		delim := e.spec.Delimiter
		if delim == "" {
			delim = ","
		}
		if bytes.HasPrefix(e.raw[c.start:c.end], []byte{'"'}) || strings.Contains(v, delim) || strings.ContainsAny(v, "\"\r\n") || v == "" && e.Columns() == 1 {
			v = strings.ReplaceAll(v, `"`, `""`)
			if bytes.Contains(e.raw, []byte("\r\n")) {
				v = strings.ReplaceAll(v, "\n", "\r\n")
			}
			v = `"` + v + `"`
		}
		return v, nil
	}
	if c.kind == "string" {
		b, err := json.Marshal(v)
		return string(b), err
	}
	// Prevent injecting structure or changing a scalar's type.
	if c.kind == "number" && json.Valid([]byte(v)) && len(v) > 0 && (v[0] == '-' || v[0] >= '0' && v[0] <= '9') ||
		c.kind == "boolean" && (v == "true" || v == "false") {
		return v, nil
	}
	return "", ErrDatasetEdit
}

func (e *DatasetEdit) build() ([]byte, error) {
	var out bytes.Buffer
	last := 0
	for _, row := range e.rows {
		for _, c := range row {
			if c.value == c.original {
				continue
			}
			v, err := e.encode(c)
			if err != nil || int64(out.Len()+c.start-last+len(v)) > editLimit(e.spec) {
				return nil, ErrDatasetEdit
			}
			out.Write(e.raw[last:c.start])
			out.WriteString(v)
			last = c.end
		}
	}
	out.Write(e.raw[last:])
	raw := out.Bytes()
	rows, err := parseEditRows(raw, e.spec)
	if err != nil || len(rows) != len(e.rows) {
		return nil, ErrDatasetEdit
	}
	for i, row := range rows {
		if len(row) != len(e.rows[i]) {
			return nil, ErrDatasetEdit
		}
		for j, c := range row {
			want := e.rows[i][j]
			if c.field != want.field || c.kind != want.kind || c.value != want.value {
				return nil, ErrDatasetEdit
			}
		}
	}
	return raw, nil
}

// SaveDataset writes only the opened data file. Failure keeps the entire edit.
// Success closes it and leaves every pending suite change in memory.
func (d *Draft) SaveDataset(p *core.Project) error {
	if d == nil || d.DataEdit == nil || p == nil || !d.Dataset.Enabled {
		return ErrDatasetEdit
	}
	e := d.DataEdit
	if e.baseline == "" || p.Store != e.store || !reflect.DeepEqual(e.spec, d.Dataset.Spec()) {
		return ErrDatasetEdit
	}
	raw, err := e.build()
	if err != nil {
		return err
	}
	_, digest, err := readEditFile(p.Store, e.spec)
	if err != nil && !os.IsNotExist(err) {
		return ErrDatasetEdit
	}
	if digest != e.baseline {
		return &core.ConflictError{Path: e.spec.File, Baseline: e.baseline, Disk: digest}
	}
	if e.Dirty() {
		if err := p.Store.SaveChecked(e.spec.File, raw, e.baseline); err != nil {
			if core.IsConflict(err) {
				return err
			}
			return ErrDatasetEdit
		}
	}
	d.DataEdit = nil
	return nil
}
