package protocol

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

// Field is the parts of RowDescription that must match across shards.
// Table OIDs differ per database, so they are ignored.
type Field struct {
	Name    string
	TypeOID uint32
}

// ParseFields reads column names and type OIDs from a RowDescription.
func ParseFields(m *Message) ([]Field, error) {
	if m == nil || m.Type != MsgRowDescription {
		return nil, fmt.Errorf("not a row description")
	}
	p := m.Payload
	if len(p) < 2 {
		return nil, fmt.Errorf("row description too short")
	}
	n := int(binary.BigEndian.Uint16(p[:2]))
	p = p[2:]
	fields := make([]Field, 0, n)
	for i := 0; i < n; i++ {
		end := bytes.IndexByte(p, 0)
		if end < 0 {
			return nil, fmt.Errorf("unterminated field name")
		}
		name := string(p[:end])
		p = p[end+1:]
		// table OID (4) + attr (2) + type OID (4) + typlen (2) + typmod (4) + format (2)
		if len(p) < 18 {
			return nil, fmt.Errorf("truncated field %q", name)
		}
		fields = append(fields, Field{
			Name:    name,
			TypeOID: binary.BigEndian.Uint32(p[6:10]),
		})
		p = p[18:]
	}
	return fields, nil
}

// ParseDataRow returns one slice per column. A nil slice means NULL,
// which is different from an empty value.
func ParseDataRow(m *Message) ([][]byte, error) {
	if m == nil || m.Type != MsgDataRow {
		return nil, fmt.Errorf("not a data row")
	}

	p := m.Payload
	if len(p) < 2 {
		return nil, fmt.Errorf("data row too short")
	}

	n := int(binary.BigEndian.Uint16(p[:2]))
	p = p[2:]
	cols := make([][]byte, n)
	for i := range n {
		if len(p) < 4 {
			return nil, fmt.Errorf("truncated length for column %d", i)
		}

		size := int32(binary.BigEndian.Uint32(p[:4]))
		p = p[4:]
		if size == -1 {
			continue // cols[i] stays nil
		}

		if size < 0 || int(size) > len(p) {
			return nil, fmt.Errorf("truncated value for column %d", i)
		}

		cols[i] = bytes.Clone(p[:size])
		p = p[size:]
	}

	return cols, nil
}

func SameSchema(a, b []Field) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].TypeOID != b[i].TypeOID {
			return false
		}
	}
	return true
}

func CommandTag(m *Message) string {
	return string(bytes.TrimRight(m.Payload, "\x00"))
}

func CommandComplete(tag string) *Message {
	return &Message{Type: MsgCommandComplete, Payload: append([]byte(tag), 0)}
}

// RowCount reads the trailing integer from a command tag: SELECT 3, UPDATE 1,
// INSERT 0 1. The last field is the row count in each case.
func RowCount(tag string) (int64, error) {
	parts := strings.Fields(tag)
	if len(parts) < 2 {
		return 0, fmt.Errorf("command tag %q has no row count", tag)
	}
	n, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("command tag %q: %w", tag, err)
	}
	return n, nil
}
