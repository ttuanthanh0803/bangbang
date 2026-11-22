package gamedata

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"strings"
	"sync"
)

// Row represents a single XML <entry> row as string field values.
// Absent XML tags are omitted from the map, matching Python's XML loader.
type Row map[string]string

// Clone returns a shallow copy of the row so callers cannot mutate catalog state.
func (r Row) Clone() Row {
	if r == nil {
		return nil
	}
	return maps.Clone(r)
}

// Table holds an immutable slice of XML rows and lazily built per-field indexes.
type Table struct {
	filename    string
	rawRowCount int
	rows        []Row
	indexes     sync.Map // map[string]map[string][]int
}

func newTable(filename string, rawRowCount int, rows []Row) *Table {
	return &Table{
		filename:    filename,
		rawRowCount: rawRowCount,
		rows:        rows,
	}
}

// Filename returns the source XML filename (e.g. "SkillTemplate_table.xml").
func (t *Table) Filename() string {
	return t.filename
}

// RawRowCount returns the number of <entry> rows parsed from the XML file before merges.
func (t *Table) RawRowCount() int {
	return t.rawRowCount
}

// Len returns the number of rows in the table after any merges.
func (t *Table) Len() int {
	return len(t.rows)
}

// Rows returns defensive clones of all rows in XML order.
func (t *Table) Rows() []Row {
	out := make([]Row, len(t.rows))
	for i, r := range t.rows {
		out[i] = r.Clone()
	}
	return out
}

func (t *Table) candidates(field, value string) []Row {
	if len(t.rows) == 0 {
		return nil
	}
	var idx map[string][]int
	if existing, ok := t.indexes.Load(field); ok {
		idx = existing.(map[string][]int)
	} else {
		built := make(map[string][]int)
		for i, r := range t.rows {
			if v, has := r[field]; has {
				built[v] = append(built[v], i)
			}
		}
		actual, _ := t.indexes.LoadOrStore(field, built)
		idx = actual.(map[string][]int)
	}
	positions := idx[value]
	if len(positions) == 0 {
		return nil
	}
	out := make([]Row, len(positions))
	for i, pos := range positions {
		out[i] = t.rows[pos]
	}
	return out
}

func parseXMLTable(filename string, raw []byte) ([]Row, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var rows []Row

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", filename, err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "entry" {
			continue
		}
		row, err := parseXMLEntry(dec, filename)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func parseXMLEntry(dec *xml.Decoder, filename string) (Row, error) {
	row := make(Row)
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("parse %s <entry>: %w", filename, err)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			text, err := readElementText(dec, filename, el.Name.Local)
			if err != nil {
				return nil, err
			}
			row[el.Name.Local] = text
		case xml.EndElement:
			if el.Name.Local == "entry" {
				return row, nil
			}
		}
	}
}

func readElementText(dec *xml.Decoder, filename, tag string) (string, error) {
	var b strings.Builder
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return "", fmt.Errorf("parse %s <%s>: %w", filename, tag, err)
		}
		switch t := tok.(type) {
		case xml.CharData:
			if depth == 1 {
				b.Write(t)
			}
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return b.String(), nil
}
